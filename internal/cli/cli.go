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

func resolveOutputDir(rootDir, defaultDir, input string) (string, error) {
	candidate := defaultDir
	if strings.TrimSpace(input) != "" {
		expanded, err := expandHome(input)
		if err != nil {
			return "", fmt.Errorf("invalid directory: %w", err)
		}
		abs, err := filepath.Abs(expanded)
		if err != nil {
			return "", fmt.Errorf("invalid directory: %w", err)
		}
		candidate = abs
	}
	candidate = filepath.Clean(candidate)
	if candidate == filepath.Clean(rootDir) {
		return "", errors.New("destination directory must be different from the source directory")
	}
	info, err := os.Stat(candidate)
	if err == nil {
		if !info.IsDir() {
			return "", fmt.Errorf("destination exists and is not a directory: %s", candidate)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("cannot use destination %s: %w", candidate, err)
	}
	return candidate, nil
}

func (s *session) askOutputDir(rootDir, defaultDir string) (string, bool, int) {
	prompt := fmt.Sprintf("Destination directory [%s]: ", defaultDir)
	for {
		line, ok, code := s.ask(prompt)
		if !ok {
			return "", false, code
		}
		dir, err := resolveOutputDir(rootDir, defaultDir, line)
		if err != nil {
			fmt.Fprintln(s.out, err)
			continue
		}
		return dir, true, 0
	}
}

func summarizePlan(files []media.File, groups []group.Group) (jobs []group.Job, removedAudio, removedSubtitles, unchanged, losingAllAudio int) {
	jobs = group.BuildJobs(groups)
	for _, j := range jobs {
		removedAudio += j.RemovedAudio
		removedSubtitles += j.RemovedSubtitles
	}
	unchanged = len(files) - len(jobs)
	losingAllAudio = group.CountFilesLosingAllAudio(groups)
	return jobs, removedAudio, removedSubtitles, unchanged, losingAllAudio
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
		fmt.Fprintln(w, formatGroupHeading(g))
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

	if useTUI(stdin, stdout) {
		res, runErr := runTUI(ctx, rootDir, *depth, ffprobePath, ffmpegPath, stdin, stdout)
		if runErr != nil {
			if ctx.Err() != nil {
				return 130
			}
			fmt.Fprintf(stderr, "%v\n", runErr)
			return 1
		}
		for _, issue := range res.issues {
			fmt.Fprintf(stderr, "%s: %v\n", issue.RelPath, issue.Err)
		}
		if res.fatalErr != nil {
			if ctx.Err() != nil {
				return 130
			}
			fmt.Fprintf(stderr, "%v\n", res.fatalErr)
			return 1
		}
		if res.noMedia {
			fmt.Fprintln(stdout, noMediaMsg)
			if len(res.issues) > 0 {
				return 1
			}
			return 0
		}
		if res.nothingToDo {
			fmt.Fprintln(stdout, nothingToDoMsg)
			if len(res.issues) > 0 {
				return 1
			}
			return 0
		}
		if res.cancelledAtPrompt {
			fmt.Fprintln(stdout, "Cancelled.")
			return 0
		}
		if res.exitCode == 130 && !res.canceled {
			return 130
		}
		for _, jobErr := range res.jobErrs {
			fmt.Fprintf(stderr, "%s: %v\n", jobErr.relPath, jobErr.err)
		}
		fmt.Fprintln(stdout, "Summary:")
		fmt.Fprintf(stdout, "processed: %d\n", res.processed)
		fmt.Fprintf(stdout, "failed: %d\n", res.failed)
		fmt.Fprintf(stdout, "unchanged: %d\n", res.unchanged)
		if res.canceled || res.exitCode == 130 {
			return 130
		}
		if res.failed > 0 || len(res.issues) > 0 {
			return 1
		}
		return 0
	}

	files, issues, err := media.Scan(ctx, rootDir, *depth, ffprobePath, nil)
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
		fmt.Fprintln(stdout, noMediaMsg)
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
		fmt.Fprintln(stdout, nothingToDoMsg)
		if hadScanIssues {
			return 1
		}
		return 0
	}

	fmt.Fprintln(stdout, "Output mode:")
	fmt.Fprintf(stdout, "1) %s (default)\n", modeLabels[0])
	fmt.Fprintf(stdout, "2) %s\n", modeLabels[1])
	fmt.Fprintf(stdout, "3) %s\n", modeLabels[2])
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

	jobs, removedAudio, removedSubtitles, unchanged, losingAllAudio := summarizePlan(files, groups)

	fmt.Fprintln(stdout, "Preview:")
	fmt.Fprintf(stdout, "%s: %d\n", labelFiles, len(jobs))
	fmt.Fprintf(stdout, "%s: %d\n", labelUnchanged, unchanged)
	fmt.Fprintf(stdout, "%s: %d\n", labelRemoveAudio, removedAudio)
	fmt.Fprintf(stdout, "%s: %d\n", labelRemoveSubs, removedSubtitles)
	fmt.Fprintf(stdout, "%s: %s\n", labelMode, modeLabels[mode])
	if mode == remux.ModeCopy {
		fmt.Fprintf(stdout, "%s: %s\n", labelOutputDir, outputRoot)
	}
	if losingAllAudio > 0 {
		fmt.Fprintln(stdout, allAudioWarning(losingAllAudio))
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
	processed, failed := 0, 0
	canceled := false

	for idx, job := range jobs {
		if ctx.Err() != nil {
			canceled = true
			break
		}
		i := idx + 1
		fmt.Fprintf(stdout, "Processing %d/%d %s\n", i, len(jobs), job.RelPath)
		execErr := runner.Execute(ctx, job, mode, outputRoot, nil)
		if execErr != nil {
			if errors.Is(execErr, context.Canceled) {
				canceled = true
				break
			}
			failed++
			fmt.Fprintf(stdout, "Failed %d/%d %s\n", i, len(jobs), job.RelPath)
			fmt.Fprintf(stderr, "%s: %v\n", job.RelPath, execErr)
			continue
		}
		processed++
		fmt.Fprintf(stdout, "Done %d/%d %s\n", i, len(jobs), job.RelPath)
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
