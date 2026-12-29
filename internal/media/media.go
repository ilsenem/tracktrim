package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var mediaExts = map[string]struct{}{
	".mkv":  {},
	".mp4":  {},
	".m4v":  {},
	".mov":  {},
	".webm": {},
	".avi":  {},
	".ts":   {},
	".m2ts": {},
	".mts":  {},
	".mpg":  {},
	".mpeg": {},
	".flv":  {},
	".wmv":  {},
	".ogv":  {},
	".3gp":  {},
}

// Stream is a normalized ffprobe stream description.
type Stream struct {
	Index         int
	CodecType     string
	CodecName     string
	Profile       string
	Channels      int
	ChannelLayout string
	SampleRate    int
	Language      string
	Title         string
	Dispositions  []string
}

// Candidate is a media file found during directory discovery.
type Candidate struct {
	Path    string // absolute
	RelPath string // relative to scan root, slash-separated
}

// ProbeResult is the normalized result of probing a media file.
type ProbeResult struct {
	Duration  float64
	Streams   []Stream
	Audio     []Stream
	Subtitles []Stream
}

// File is a scanned media file.
type File struct {
	Path      string // absolute
	RelPath   string // relative to scan root, slash-separated
	Size      int64
	Duration  float64
	MtimeNS   int64
	FileMode  fs.FileMode // permission bits of the source file
	Streams   []Stream
	Audio     []Stream
	Subtitles []Stream
}

// ScanIssue is a non-fatal error encountered while scanning a path.
type ScanIssue struct {
	RelPath string
	Err     error
}

func pathDepth(relSlash string) int {
	return strings.Count(relSlash, "/")
}

func discover(ctx context.Context, root string, depth int) ([]Candidate, []ScanIssue, error) {
	var candidates []Candidate
	var issues []ScanIssue
	cleanRoot := filepath.Clean(root)

	walkErr := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			if filepath.Clean(path) == cleanRoot {
				return err
			}
			rel, relErr := filepath.Rel(root, path)
			relSlash := filepath.ToSlash(rel)
			if relErr != nil {
				relSlash = filepath.ToSlash(path)
			}
			issues = append(issues, ScanIssue{RelPath: relSlash, Err: err})
			return nil
		}

		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		relSlash := filepath.ToSlash(rel)

		if d.IsDir() {
			if relSlash != "." && strings.HasPrefix(d.Name(), ".tracktrim-") {
				return fs.SkipDir
			}
			if relSlash != "." && pathDepth(relSlash) >= depth {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 || !d.Type().IsRegular() {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".tracktrim-") {
			return nil
		}
		if pathDepth(relSlash) > depth {
			return nil
		}
		if _, ok := mediaExts[strings.ToLower(filepath.Ext(d.Name()))]; !ok {
			return nil
		}
		candidates = append(candidates, Candidate{Path: path, RelPath: relSlash})
		return nil
	})
	if walkErr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, issues, ctxErr
		}
		if errors.Is(walkErr, context.Canceled) || errors.Is(walkErr, context.DeadlineExceeded) {
			return nil, issues, walkErr
		}
		return nil, issues, walkErr
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, issues, ctxErr
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].RelPath < candidates[j].RelPath
	})
	return candidates, issues, nil
}

type probeJSON struct {
	Format *struct {
		Duration json.RawMessage `json:"duration"`
	} `json:"format"`
	Streams *[]probeStreamJSON `json:"streams"`
}

type probeStreamJSON struct {
	Index         int             `json:"index"`
	CodecType     string          `json:"codec_type"`
	CodecName     string          `json:"codec_name"`
	Profile       string          `json:"profile"`
	Channels      json.RawMessage `json:"channels"`
	ChannelLayout string          `json:"channel_layout"`
	SampleRate    json.RawMessage `json:"sample_rate"`
	Tags          struct {
		Language string `json:"language"`
		Title    string `json:"title"`
	} `json:"tags"`
	Disposition map[string]int `json:"disposition"`
}

func rawInt(raw json.RawMessage) int {
	if len(raw) == 0 || string(raw) == "null" {
		return 0
	}
	var n int
	if err := json.Unmarshal(raw, &n); err == nil {
		return n
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		v, err := strconv.Atoi(strings.TrimSpace(s))
		if err == nil {
			return v
		}
	}
	return 0
}

func rawFloat(raw json.RawMessage) float64 {
	if len(raw) == 0 || string(raw) == "null" {
		return 0
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
		if err == nil {
			return f
		}
		return 0
	}
	var f float64
	if err := json.Unmarshal(raw, &f); err == nil {
		return f
	}
	return 0
}

func parseProbeJSON(data []byte) (ProbeResult, error) {
	var raw probeJSON
	if err := json.Unmarshal(data, &raw); err != nil {
		return ProbeResult{}, fmt.Errorf("parse ffprobe json: %w", err)
	}
	if raw.Streams == nil {
		return ProbeResult{}, errors.New("ffprobe output missing streams")
	}

	res := ProbeResult{}
	if raw.Format != nil {
		res.Duration = rawFloat(raw.Format.Duration)
	}
	res.Streams = make([]Stream, 0, len(*raw.Streams))
	for _, rs := range *raw.Streams {
		s := Stream{
			Index:         rs.Index,
			CodecType:     rs.CodecType,
			CodecName:     strings.TrimSpace(rs.CodecName),
			Profile:       strings.TrimSpace(rs.Profile),
			Channels:      rawInt(rs.Channels),
			ChannelLayout: strings.TrimSpace(rs.ChannelLayout),
			SampleRate:    rawInt(rs.SampleRate),
			Language:      strings.ToLower(strings.TrimSpace(rs.Tags.Language)),
			Title:         strings.TrimSpace(rs.Tags.Title),
		}
		if s.CodecName == "" {
			s.CodecName = "unknown"
		}
		if s.Language == "" {
			s.Language = "und"
		}
		if len(rs.Disposition) > 0 {
			flags := make([]string, 0, len(rs.Disposition))
			for name, value := range rs.Disposition {
				if name == "none" || value == 0 {
					continue
				}
				flags = append(flags, name)
			}
			sort.Strings(flags)
			if len(flags) > 0 {
				s.Dispositions = flags
			}
		}
		res.Streams = append(res.Streams, s)
	}
	sort.Slice(res.Streams, func(i, j int) bool {
		return res.Streams[i].Index < res.Streams[j].Index
	})
	for _, s := range res.Streams {
		switch s.CodecType {
		case "audio":
			res.Audio = append(res.Audio, s)
		case "subtitle":
			res.Subtitles = append(res.Subtitles, s)
		}
	}
	return res, nil
}

func lastNonEmptyLine(s string) string {
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" {
			return line
		}
	}
	return ""
}

// ProbeStreams probes a media file and returns normalized metadata.
func ProbeStreams(ctx context.Context, ffprobePath, path string) (ProbeResult, error) {
	cmd := exec.CommandContext(ctx, ffprobePath,
		"-v", "error",
		"-print_format", "json",
		"-show_format",
		"-show_streams",
		path,
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ProbeResult{}, fmt.Errorf("ffprobe %s: %w", path, ctxErr)
		}
		line := lastNonEmptyLine(stderr.String())
		if len(line) > 500 {
			line = line[len(line)-500:]
		}
		if line != "" {
			return ProbeResult{}, fmt.Errorf("ffprobe %s: %w: %s", path, err, line)
		}
		return ProbeResult{}, fmt.Errorf("ffprobe %s: %w", path, err)
	}
	res, err := parseProbeJSON(stdout.Bytes())
	if err != nil {
		return ProbeResult{}, fmt.Errorf("ffprobe %s: %w", path, err)
	}
	return res, nil
}

func probeFile(ctx context.Context, ffprobePath, path, rel string) (File, bool, error) {
	pr, err := ProbeStreams(ctx, ffprobePath, path)
	if err != nil {
		return File{}, false, err
	}
	hasVideo := false
	for _, s := range pr.Streams {
		if s.CodecType == "video" {
			hasVideo = true
			break
		}
	}
	if !hasVideo {
		return File{}, false, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return File{}, false, err
	}
	return File{
		Path:      path,
		RelPath:   rel,
		Size:      info.Size(),
		Duration:  pr.Duration,
		MtimeNS:   info.ModTime().UnixNano(),
		FileMode:  info.Mode().Perm(),
		Streams:   pr.Streams,
		Audio:     pr.Audio,
		Subtitles: pr.Subtitles,
	}, true, nil
}

type probeOutcome struct {
	cand Candidate
	file File
	ok   bool
	err  error
}

// Scan discovers media files under root up to depth and probes them concurrently.
func Scan(ctx context.Context, root string, depth int, ffprobePath string, onProgress func(done, total int)) ([]File, []ScanIssue, error) {
	candidates, issues, err := discover(ctx, root, depth)
	if err != nil {
		return nil, issues, err
	}

	total := len(candidates)
	if total == 0 {
		sort.SliceStable(issues, func(i, j int) bool {
			if issues[i].RelPath != issues[j].RelPath {
				return issues[i].RelPath < issues[j].RelPath
			}
			return issues[i].Err.Error() < issues[j].Err.Error()
		})
		return nil, issues, ctx.Err()
	}

	workers := runtime.GOMAXPROCS(0)
	if workers > 8 {
		workers = 8
	}
	if workers < 1 {
		workers = 1
	}

	jobs := make(chan Candidate, total)
	for _, c := range candidates {
		jobs <- c
	}
	close(jobs)

	results := make(chan probeOutcome, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for cand := range jobs {
				if ctxErr := ctx.Err(); ctxErr != nil {
					results <- probeOutcome{cand: cand, err: ctxErr}
					continue
				}
				pctx, cancel := context.WithTimeout(ctx, 120*time.Second)
				f, ok, perr := probeFile(pctx, ffprobePath, cand.Path, cand.RelPath)
				cancel()
				results <- probeOutcome{cand: cand, file: f, ok: ok, err: perr}
			}
		}()
	}
	go func() {
		wg.Wait()
		close(results)
	}()

	files := make([]File, 0, total)
	done := 0
	for out := range results {
		done++
		if out.err != nil {
			issues = append(issues, ScanIssue{RelPath: out.cand.RelPath, Err: out.err})
		} else if out.ok {
			files = append(files, out.file)
		}
		if onProgress != nil {
			onProgress(done, total)
		}
	}

	sort.Slice(files, func(i, j int) bool {
		return files[i].RelPath < files[j].RelPath
	})
	sort.SliceStable(issues, func(i, j int) bool {
		if issues[i].RelPath != issues[j].RelPath {
			return issues[i].RelPath < issues[j].RelPath
		}
		return issues[i].Err.Error() < issues[j].Err.Error()
	})
	if ctxErr := ctx.Err(); ctxErr != nil {
		return files, issues, ctxErr
	}
	return files, issues, nil
}
