package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"tracktrim/internal/group"
	"tracktrim/internal/media"
	"tracktrim/internal/remux"
)

const usageText = `Usage: tracktrim [--depth N] [PATH]

Recursively find media files, interactively choose which audio and subtitle
tracks to keep per file group, and remux without re-encoding.

Options:
  --depth N   Directory depth to scan (default 1; 0 = current directory only)
  -h, --help  Show this help
`

type session struct {
	ctx      context.Context
	prompter *prompter
	out      io.Writer
	errOut   io.Writer
}

func (s *session) ask(prompt string) (string, bool, int) {
	line, err := s.prompter.readLine(s.ctx, prompt)
	if err == nil {
		return line, true, 0
	}
	if s.ctx.Err() != nil {
		return "", false, 130
	}
	if errors.Is(err, errCancelled) {
		fmt.Fprintln(s.out, "Cancelled.")
		return "", false, 0
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return "", false, 130
	}
	fmt.Fprintf(s.errOut, "%v\n", err)
	return "", false, 1
}

func (s *session) askKeep(prompt string, n int) ([]bool, bool, int) {
	for {
		line, ok, code := s.ask(prompt)
		if !ok {
			return nil, false, code
		}
		keep, err := parseKeep(line, n)
		if err == nil {
			return keep, true, 0
		}
		fmt.Fprintf(s.out, "Invalid selection: %v\n", err)
	}
}

func (s *session) askOutputDir(rootDir, defaultDir string) (string, bool, int) {
	cleanRoot := filepath.Clean(rootDir)
	prompt := fmt.Sprintf("Destination directory [%s]: ", defaultDir)
	for {
		line, ok, code := s.ask(prompt)
		if !ok {
			return "", false, code
		}
		candidate := defaultDir
		if line != "" {
			expanded, err := expandHome(line)
			if err != nil {
				fmt.Fprintf(s.out, "Invalid directory: %v\n", err)
				continue
			}
			abs, err := filepath.Abs(expanded)
			if err != nil {
				fmt.Fprintf(s.out, "Invalid directory: %v\n", err)
				continue
			}
			candidate = abs
		}
		candidate = filepath.Clean(candidate)
		if candidate == cleanRoot {
			fmt.Fprintln(s.out, "Destination directory must be different from the source directory.")
			continue
		}
		info, err := os.Stat(candidate)
		if err == nil {
			if !info.IsDir() {
				fmt.Fprintf(s.out, "Destination exists and is not a directory: %s\n", candidate)
				continue
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(s.out, "Cannot use destination %s: %v\n", candidate, err)
			continue
		}
		return candidate, true, 0
	}
}

func formatKeep(keep []bool) (kept, removed string) {
	var keptNums, removedNums []string
	for i, k := range keep {
		num := fmt.Sprintf("%d", i+1)
		if k {
			keptNums = append(keptNums, num)
		} else {
			removedNums = append(removedNums, num)
		}
	}
	label := func(nums []string) string {
		if len(nums) == 0 {
			return "none"
		}
		if len(nums) == len(keep) {
			return "all"
		}
		return strings.Join(nums, ", ")
	}
	return label(keptNums), label(removedNums)
}

func formatStream(s media.Stream) string {
	var parts []string
	codec := s.CodecName
	if s.CodecType == "audio" && s.Profile != "" {
		if codec != "" {
			codec += " (" + s.Profile + ")"
		} else {
			codec = "(" + s.Profile + ")"
		}
	}
	if codec != "" {
		parts = append(parts, codec)
	}
	if s.CodecType == "audio" {
		if s.ChannelLayout != "" {
			parts = append(parts, s.ChannelLayout)
		} else if s.Channels > 0 {
			parts = append(parts, fmt.Sprintf("%dch", s.Channels))
		}
		if s.SampleRate > 0 {
			parts = append(parts, fmt.Sprintf("%d Hz", s.SampleRate))
		}
	}
	if s.Language != "" {
		parts = append(parts, s.Language)
	}
	if s.Title != "" {
		parts = append(parts, fmt.Sprintf("%q", s.Title))
	}
	parts = append(parts, s.Dispositions...)
	return strings.Join(parts, ", ")
}

func writeTrackSection(w io.Writer, title string, streams []media.Stream) {
	if len(streams) == 0 {
		fmt.Fprintf(w, "%s: none\n", title)
		return
	}
	fmt.Fprintf(w, "%s:\n", title)
	for i, s := range streams {
		fmt.Fprintf(w, "  %d) %s\n", i+1, formatStream(s))
	}
}

func writeGroupsOverview(w io.Writer, groups []group.Group) {
	for _, g := range groups {
		fmt.Fprintf(w, "%s — %d files", g.ID, len(g.Files))
		if len(g.Files) > 0 {
			limit := len(g.Files)
			if limit > 3 {
				limit = 3
			}
			examples := make([]string, 0, limit)
			for _, f := range g.Files[:limit] {
				examples = append(examples, f.RelPath)
			}
			fmt.Fprintf(w, ": %s", strings.Join(examples, ", "))
			if len(g.Files) > 3 {
				fmt.Fprintf(w, " ... +%d more", len(g.Files)-3)
			}
		}
		fmt.Fprintln(w)
		writeTrackSection(w, "Audio", g.Audio)
		writeTrackSection(w, "Subtitles", g.Subtitles)
	}
}

func Run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if ctx.Err() != nil {
		return 130
	}

	flags := flag.NewFlagSet("tracktrim", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() {}
	depth := flags.Int("depth", 1, "scan depth")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, usageText)
			return 0
		}
		fmt.Fprintf(stderr, "%v\n", err)
		fmt.Fprint(stderr, usageText)
		return 2
	}
	argError := func(format string, a ...any) int {
		fmt.Fprintf(stderr, format+"\n", a...)
		fmt.Fprint(stderr, usageText)
		return 2
	}
	if flags.NArg() > 1 {
		return argError("unexpected positional argument: %s", flags.Arg(1))
	}
	if *depth < 0 {
		return argError("depth must be >= 0")
	}
	rawPath := "."
	if flags.NArg() == 1 {
		rawPath = flags.Arg(0)
	}
	if rawPath == "" {
		return argError("path must not be empty")
	}
	absPath, err := filepath.Abs(rawPath)
	if err != nil {
		return argError("invalid path %q: %v", rawPath, err)
	}
	rootDir, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		return argError("invalid path %q: %v", rawPath, err)
	}
	rootInfo, err := os.Stat(rootDir)
	if err != nil {
		return argError("invalid path %q: %v", rawPath, err)
	}
	if !rootInfo.IsDir() {
		return argError("path is not a directory: %s", rawPath)
	}

	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		fmt.Fprintln(stderr, "ffmpeg not found in PATH")
		return 127
	}
	ffprobePath, err := exec.LookPath("ffprobe")
	if err != nil {
		fmt.Fprintln(stderr, "ffprobe not found in PATH")
		return 127
	}

	terminal := isTerminal(stdout)
	var onScanProgress func(done, total int)
	if terminal {
		onScanProgress = func(done, total int) {
			fmt.Fprintf(stdout, "\rAnalyzed %d/%d", done, total)
			if done == total {
				fmt.Fprintln(stdout)
			}
		}
	}

	files, issues, err := media.Scan(ctx, rootDir, *depth, ffprobePath, onScanProgress)
	if err != nil {
		if ctx.Err() != nil {
			return 130
		}
		fmt.Fprintf(stderr, "%v\n", err)
		return 1
	}
	if ctx.Err() != nil {
		return 130
	}

	writeIssues := func() {
		for _, issue := range issues {
			fmt.Fprintf(stderr, "%s: %v\n", issue.RelPath, issue.Err)
		}
	}
	if len(files) == 0 {
		if len(issues) > 0 {
			writeIssues()
			return 1
		}
		fmt.Fprintln(stdout, "No media files found")
		return 0
	}
	hadScanIssues := len(issues) > 0
	if hadScanIssues {
		writeIssues()
	}

	groups := group.BuildGroups(files)
	writeGroupsOverview(stdout, groups)

	s := &session{
		ctx:      ctx,
		prompter: newPrompter(stdin, stdout),
		out:      stdout,
		errOut:   stderr,
	}

	for gi := range groups {
		g := &groups[gi]
		if len(g.Audio) > 0 {
			keep, ok, code := s.askKeep(
				fmt.Sprintf("%s audio — keep [Enter=all, \"none\", numbers]: ", g.ID),
				len(g.Audio),
			)
			if !ok {
				return code
			}
			g.KeepAudio = keep
			kept, removed := formatKeep(keep)
			fmt.Fprintf(stdout, "Keep: %s; remove: %s\n", kept, removed)
		}
		if len(g.Subtitles) > 0 {
			keep, ok, code := s.askKeep(
				fmt.Sprintf("%s subtitles — keep [Enter=all, \"none\", numbers]: ", g.ID),
				len(g.Subtitles),
			)
			if !ok {
				return code
			}
			g.KeepSubtitles = keep
			kept, removed := formatKeep(keep)
			fmt.Fprintf(stdout, "Keep: %s; remove: %s\n", kept, removed)
		}
	}
	if ctx.Err() != nil {
		return 130
	}

	jobs := group.BuildJobs(groups)
	if len(jobs) == 0 {
		fmt.Fprintln(stdout, "No tracks selected for removal. Nothing to do.")
		if hadScanIssues {
			return 1
		}
		return 0
	}

	fmt.Fprintln(stdout, "Output mode:")
	fmt.Fprintln(stdout, "1) copy changed files to another directory (default)")
	fmt.Fprintln(stdout, "2) back up originals as <file>.bak and replace")
	fmt.Fprintln(stdout, "3) replace originals")
	var mode remux.Mode
	for {
		line, ok, code := s.ask("Mode [1]: ")
		if !ok {
			return code
		}
		switch line {
		case "", "1":
			mode = remux.ModeCopy
		case "2":
			mode = remux.ModeBackup
		case "3":
			mode = remux.ModeReplace
		default:
			fmt.Fprintf(stdout, "Invalid mode %q; enter 1, 2, or 3.\n", line)
			continue
		}
		break
	}

	var outputRoot string
	if mode == remux.ModeCopy {
		defaultOut := filepath.Join(filepath.Dir(rootDir), filepath.Base(rootDir)+"-out")
		var ok bool
		var code int
		outputRoot, ok, code = s.askOutputDir(rootDir, defaultOut)
		if !ok {
			return code
		}
	}

	var removedAudio, removedSubtitles int
	for _, j := range jobs {
		removedAudio += j.RemovedAudio
		removedSubtitles += j.RemovedSubtitles
	}
	unchanged := len(files) - len(jobs)
	losingAllAudio := group.CountFilesLosingAllAudio(groups)

	fmt.Fprintln(stdout, "Preview:")
	fmt.Fprintf(stdout, "files to process: %d\n", len(jobs))
	fmt.Fprintf(stdout, "unchanged: %d\n", unchanged)
	fmt.Fprintf(stdout, "audio tracks to remove: %d\n", removedAudio)
	fmt.Fprintf(stdout, "subtitles to remove: %d\n", removedSubtitles)
	switch mode {
	case remux.ModeCopy:
		fmt.Fprintln(stdout, "mode: copy changed files to another directory")
		fmt.Fprintf(stdout, "output directory: %s\n", outputRoot)
	case remux.ModeBackup:
		fmt.Fprintln(stdout, "mode: back up originals as <file>.bak and replace")
	case remux.ModeReplace:
		fmt.Fprintln(stdout, "mode: replace originals")
	}
	if losingAllAudio > 0 {
		fmt.Fprintf(stdout, "Warning: %d file(s) will lose all audio tracks.\n", losingAllAudio)
	}

	answer, ok, code := s.ask("Proceed? [y/N]: ")
	if !ok {
		return code
	}
	if !strings.EqualFold(answer, "y") && !strings.EqualFold(answer, "yes") {
		fmt.Fprintln(stdout, "Cancelled.")
		return 0
	}
	if ctx.Err() != nil {
		return 130
	}

	if mode == remux.ModeCopy {
		if err := os.MkdirAll(outputRoot, 0o755); err != nil {
			if ctx.Err() != nil {
				return 130
			}
			fmt.Fprintf(stderr, "create output directory: %v\n", err)
			return 1
		}
	}

	runner := remux.Runner{FFmpegPath: ffmpegPath, FFprobePath: ffprobePath}
	var totalBytes int64
	for _, j := range jobs {
		totalBytes += j.Size
	}
	var completedBytes int64
	processed, failed := 0, 0
	canceled := false

	for idx, job := range jobs {
		if ctx.Err() != nil {
			canceled = true
			break
		}
		i := idx + 1
		if terminal {
			renderProgress(stdout, i, len(jobs), completedBytes, totalBytes, job,
				remux.Progress{Known: job.Duration > 0, Fraction: 0})
		} else {
			fmt.Fprintf(stdout, "Processing %d/%d %s\n", i, len(jobs), job.RelPath)
		}

		var progressCb func(remux.Progress)
		if terminal {
			progressCb = func(p remux.Progress) {
				renderProgress(stdout, i, len(jobs), completedBytes, totalBytes, job, p)
			}
		}
		execErr := runner.Execute(ctx, job, mode, outputRoot, progressCb)
		if terminal {
			fmt.Fprintln(stdout)
		} else {
			fmt.Fprintf(stdout, "Done %d/%d %s\n", i, len(jobs), job.RelPath)
		}
		if execErr != nil {
			if errors.Is(execErr, context.Canceled) {
				canceled = true
				break
			}
			failed++
			fmt.Fprintf(stderr, "%s: %v\n", job.RelPath, execErr)
			completedBytes += job.Size
			continue
		}
		processed++
		completedBytes += job.Size
	}

	fmt.Fprintln(stdout, "Summary:")
	fmt.Fprintf(stdout, "processed: %d\n", processed)
	fmt.Fprintf(stdout, "failed: %d\n", failed)
	fmt.Fprintf(stdout, "unchanged: %d\n", unchanged)

	if canceled || ctx.Err() != nil {
		return 130
	}
	if failed > 0 || hadScanIssues {
		return 1
	}
	return 0
}
