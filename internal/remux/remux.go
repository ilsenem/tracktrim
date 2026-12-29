package remux

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"tracktrim/internal/group"
	"tracktrim/internal/media"
)

// Mode selects how remuxed output is committed.
type Mode int

const (
	ModeCopy Mode = iota
	ModeBackup
	ModeReplace
)

// Progress reports ffmpeg progress for the current job.
type Progress struct {
	Known    bool
	Fraction float64
}

// Runner executes ffmpeg/ffprobe for remux jobs.
type Runner struct {
	FFmpegPath  string
	FFprobePath string
}

// FFmpegArgs builds the stream-copy remux arguments for a job.
func FFmpegArgs(job group.Job, tempPath string) []string {
	args := []string{
		"-hide_banner",
		"-loglevel", "error",
		"-nostdin",
		"-progress", "pipe:1",
		"-i", job.Source,
	}
	for _, s := range job.KeptStreams {
		args = append(args, "-map", fmt.Sprintf("0:%d", s.Index))
	}
	args = append(args,
		"-map_metadata", "0",
		"-map_chapters", "0",
		"-c", "copy",
	)
	for i, s := range job.KeptStreams {
		flags := strings.Join(s.Dispositions, "+")
		if flags == "" {
			flags = "0"
		}
		args = append(args, fmt.Sprintf("-disposition:%d", i), flags)
	}
	args = append(args, "-y", tempPath)
	return args
}

func lstatExists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return false, err
}

// Execute remuxes one job and commits it in the requested mode.
func (r Runner) Execute(
	ctx context.Context,
	job group.Job,
	mode Mode,
	outputRoot string,
	onProgress func(Progress),
) (err error) {
	var dest, backup string
	switch mode {
	case ModeCopy:
		dest = filepath.Join(outputRoot, filepath.FromSlash(job.RelPath))
		exists, statErr := lstatExists(dest)
		if statErr != nil {
			return fmt.Errorf("check destination: %w", statErr)
		}
		if exists {
			return fmt.Errorf("destination exists: %s", dest)
		}
	case ModeBackup:
		dest = job.Source
		backup = job.Source + ".bak"
		exists, statErr := lstatExists(backup)
		if statErr != nil {
			return fmt.Errorf("check backup: %w", statErr)
		}
		if exists {
			return fmt.Errorf("backup exists: %s", backup)
		}
	case ModeReplace:
		dest = job.Source
	default:
		return fmt.Errorf("unsupported mode: %d", mode)
	}

	var dir string
	if mode == ModeCopy {
		dir = filepath.Dir(dest)
		if mkErr := os.MkdirAll(dir, 0o755); mkErr != nil {
			return fmt.Errorf("create destination directory: %w", mkErr)
		}
	} else {
		dir = filepath.Dir(job.Source)
	}

	tempFile, createErr := os.CreateTemp(dir, ".tracktrim-*"+filepath.Ext(job.Source))
	if createErr != nil {
		return fmt.Errorf("create temp file: %w", createErr)
	}
	tempPath := tempFile.Name()
	if closeErr := tempFile.Close(); closeErr != nil {
		_ = os.Remove(tempPath)
		return fmt.Errorf("close temp file: %w", closeErr)
	}

	defer func() {
		if rmErr := os.Remove(tempPath); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
			err = errors.Join(err, rmErr)
		}
	}()

	if runErr := r.runFFmpeg(ctx, job, tempPath, onProgress); runErr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return runErr
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}

	if verifyErr := r.verifyResult(ctx, job, tempPath); verifyErr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return verifyErr
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}

	if chmodErr := os.Chmod(tempPath, job.FileMode.Perm()); chmodErr != nil {
		return fmt.Errorf("set output permissions: %w", chmodErr)
	}

	info, statErr := os.Stat(job.Source)
	if statErr != nil {
		return fmt.Errorf("stat source: %w", statErr)
	}
	if info.Size() != job.Size || info.ModTime().UnixNano() != job.MtimeNS {
		return fmt.Errorf("source changed during processing: %s", job.Source)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}

	switch mode {
	case ModeCopy:
		exists, lstatErr := lstatExists(dest)
		if lstatErr != nil {
			return fmt.Errorf("check destination: %w", lstatErr)
		}
		if exists {
			return fmt.Errorf("destination exists: %s", dest)
		}
		if renameErr := os.Rename(tempPath, dest); renameErr != nil {
			return fmt.Errorf("move output to destination: %w", renameErr)
		}
		return nil
	case ModeBackup:
		exists, lstatErr := lstatExists(backup)
		if lstatErr != nil {
			return fmt.Errorf("check backup: %w", lstatErr)
		}
		if exists {
			return fmt.Errorf("backup exists: %s", backup)
		}
		if renameErr := os.Rename(job.Source, backup); renameErr != nil {
			return fmt.Errorf("move source to backup: %w", renameErr)
		}
		if renameErr := os.Rename(tempPath, job.Source); renameErr != nil {
			if restoreErr := os.Rename(backup, job.Source); restoreErr != nil {
				return errors.Join(renameErr, restoreErr, fmt.Errorf("backup remains at %s", backup))
			}
			return renameErr
		}
		return nil
	case ModeReplace:
		if renameErr := os.Rename(tempPath, job.Source); renameErr != nil {
			return fmt.Errorf("replace source: %w", renameErr)
		}
		return nil
	}
	return nil
}

func streamHasDisposition(s media.Stream, name string) bool {
	for _, d := range s.Dispositions {
		if d == name {
			return true
		}
	}
	return false
}

func (r Runner) verifyResult(ctx context.Context, job group.Job, tempPath string) error {
	info, err := os.Stat(tempPath)
	if err != nil {
		return fmt.Errorf("stat output: %w", err)
	}
	if info.Size() <= 0 {
		return fmt.Errorf("ffmpeg output is empty: %s", tempPath)
	}

	pctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	out, probeErr := media.ProbeStreams(pctx, r.FFprobePath, tempPath)
	cancel()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if probeErr != nil {
		return fmt.Errorf("verify output: %w", probeErr)
	}

	if len(out.Streams) != len(job.KeptStreams) {
		return fmt.Errorf("verify output: stream count %d, want %d", len(out.Streams), len(job.KeptStreams))
	}
	for i := range job.KeptStreams {
		got := out.Streams[i]
		want := job.KeptStreams[i]
		if got.CodecType != want.CodecType || got.CodecName != want.CodecName {
			return fmt.Errorf("verify output: stream %d is %s/%s, want %s/%s",
				i, got.CodecType, got.CodecName, want.CodecType, want.CodecName)
		}
		if want.CodecType == "audio" || want.CodecType == "subtitle" {
			for _, flag := range []string{"default", "forced"} {
				if streamHasDisposition(got, flag) != streamHasDisposition(want, flag) {
					return fmt.Errorf("verify output: stream %d disposition %q mismatch", i, flag)
				}
			}
		}
	}
	if job.Duration > 0 {
		tolerance := 0.01 * job.Duration
		if tolerance < 2.0 {
			tolerance = 2.0
		}
		if math.Abs(out.Duration-job.Duration) > tolerance {
			return fmt.Errorf("verify output: duration %.3f, want %.3f +/- %.3f", out.Duration, job.Duration, tolerance)
		}
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	return nil
}

// readLinesLimited reads lines from r, truncating each line to maxLen bytes
// while still draining the full input. A trailing newline is not included.
func readLinesLimited(r io.Reader, maxLen int, fn func(string)) error {
	if maxLen < 1 {
		maxLen = 1
	}
	br := bufio.NewReaderSize(r, maxLen)
	line := make([]byte, 0, maxLen)
	flush := func() {
		fn(strings.TrimRight(string(line), "\r\n"))
		line = line[:0]
	}
	for {
		chunk, err := br.ReadSlice('\n')
		if len(chunk) > 0 {
			if len(line) < maxLen {
				room := maxLen - len(line)
				if len(chunk) > room {
					line = append(line, chunk[:room]...)
				} else {
					line = append(line, chunk...)
				}
			}
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err == nil || len(line) > 0 {
			flush()
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

func clampFraction(f float64) float64 {
	if f < 0 {
		return 0
	}
	if f > 1 {
		return 1
	}
	return f
}

func (r Runner) runFFmpeg(ctx context.Context, job group.Job, tempPath string, onProgress func(Progress)) error {
	cmd := exec.CommandContext(ctx, r.FFmpegPath, FFmpegArgs(job, tempPath)...)
	cmd.WaitDelay = 5 * time.Second

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("ffmpeg stdout pipe: %w", err)
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("ffmpeg stderr pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return fmt.Errorf("start ffmpeg: %w", err)
	}

	stderrDone := make(chan struct{})
	var stderrLines []string
	var stderrReadErr error
	go func() {
		defer close(stderrDone)
		stderrReadErr = readLinesLimited(stderrPipe, 64*1024, func(line string) {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				return
			}
			stderrLines = append(stderrLines, trimmed)
			if len(stderrLines) > 20 {
				stderrLines = stderrLines[len(stderrLines)-20:]
			}
		})
	}()

	var currentUS int64
	var blockUS, blockMS int64
	var blockHasUS, blockHasMS bool
	emit := func(f float64, known bool) {
		if onProgress != nil {
			onProgress(Progress{Known: known, Fraction: clampFraction(f)})
		}
	}

	stdoutReadErr := readLinesLimited(stdoutPipe, 64*1024, func(line string) {
		line = strings.TrimSpace(line)
		if line == "" {
			return
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return
		}
		switch key {
		case "out_time_us":
			if v, parseErr := strconv.ParseInt(value, 10, 64); parseErr == nil {
				blockUS = v
				blockHasUS = true
			}
		case "out_time_ms":
			if v, parseErr := strconv.ParseInt(value, 10, 64); parseErr == nil {
				blockMS = v
				blockHasMS = true
			}
		case "progress":
			if blockHasUS {
				currentUS = blockUS
			} else if blockHasMS {
				currentUS = blockMS
			}
			if value == "end" {
				emit(1, true)
			} else {
				known := job.Duration > 0
				frac := 0.0
				if known {
					frac = float64(currentUS) / (job.Duration * 1e6)
				}
				emit(frac, known)
			}
			blockUS, blockMS = 0, 0
			blockHasUS, blockHasMS = false, false
		}
	})

	<-stderrDone
	waitErr := cmd.Wait()

	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}

	var errs []error
	if waitErr != nil {
		exitCode := -1
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		}
		if detail := strings.Join(stderrLines, " | "); detail != "" {
			errs = append(errs, fmt.Errorf("ffmpeg failed (exit code %d): %s", exitCode, detail))
		} else {
			errs = append(errs, fmt.Errorf("ffmpeg failed (exit code %d): %w", exitCode, waitErr))
		}
	}
	if stdoutReadErr != nil {
		errs = append(errs, fmt.Errorf("read ffmpeg stdout: %w", stdoutReadErr))
	}
	if stderrReadErr != nil {
		errs = append(errs, fmt.Errorf("read ffmpeg stderr: %w", stderrReadErr))
	}
	return errors.Join(errs...)
}
