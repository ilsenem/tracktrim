package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"tracktrim/internal/group"
	"tracktrim/internal/media"
	"tracktrim/internal/remux"
)

type stage int

const (
	stageScanning stage = iota
	stageGroup
	stageMode
	stageDestination
	stagePreview
	stageProcessing
	stageDone
)

type jobStatus int

const (
	jobPending jobStatus = iota
	jobRunning
	jobDone
	jobFailed
)

type jobView struct {
	job    group.Job
	status jobStatus
	err    error
}

type jobError struct {
	relPath string
	err     error
}

type tuiResult struct {
	exitCode          int
	files             []media.File
	issues            []media.ScanIssue
	jobErrs           []jobError
	processed         int
	failed            int
	unchanged         int
	fatalErr          error
	noMedia           bool
	nothingToDo       bool
	cancelledAtPrompt bool
	canceled          bool
}

type scanProgressMsg struct {
	done  int
	total int
}

type scanDoneMsg struct {
	files  []media.File
	issues []media.ScanIssue
	err    error
}

type ctxCancelMsg struct{}

type jobDoneMsg struct {
	index int
	err   error
}

type tuiModel struct {
	ctx     context.Context
	cancel  context.CancelFunc
	program *tea.Program

	rootDir     string
	depth       int
	ffprobePath string
	runner      remux.Runner
	stage       stage
	width       int
	height      int

	scanDone  int
	scanTotal int

	files  []media.File
	issues []media.ScanIssue
	groups []group.Group

	groupIdx int
	cursor   int

	mode       remux.Mode
	modeCursor int

	defaultOutputRoot string
	destInput         string
	destErr           string
	outputRoot        string

	jobs      []jobView
	current   int
	processed int
	failed    int
	unchanged int

	cancelRequested bool

	cancelledAtPrompt bool
	nothingToDo       bool
	noMedia           bool

	fatalErr error
	jobErrs  []jobError
	exitCode int
	quit     bool
}

func runTUI(
	ctx context.Context,
	rootDir string,
	depth int,
	ffprobePath, ffmpegPath string,
	stdin io.Reader,
	stdout io.Writer,
) (tuiResult, error) {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	m := &tuiModel{
		ctx:         runCtx,
		cancel:      cancel,
		rootDir:     rootDir,
		depth:       depth,
		ffprobePath: ffprobePath,
		runner:      remux.Runner{FFmpegPath: ffmpegPath, FFprobePath: ffprobePath},
		width:       80,
		height:      24,
	}
	p := tea.NewProgram(
		m,
		tea.WithAltScreen(),
		tea.WithInput(stdin),
		tea.WithOutput(stdout),
		tea.WithoutSignalHandler(),
	)
	m.program = p

	finalModel, err := p.Run()
	if fm, ok := finalModel.(*tuiModel); ok && fm != nil {
		m = fm
	}
	res := m.result()
	if err != nil {
		return res, err
	}
	return res, nil
}

func (m *tuiModel) result() tuiResult {
	processingReached := len(m.jobs) > 0
	return tuiResult{
		exitCode:          m.exitCode,
		files:             m.files,
		issues:            m.issues,
		jobErrs:           m.jobErrs,
		processed:         m.processed,
		failed:            m.failed,
		unchanged:         m.unchanged,
		fatalErr:          m.fatalErr,
		noMedia:           m.noMedia,
		nothingToDo:       m.nothingToDo,
		cancelledAtPrompt: m.cancelledAtPrompt,
		canceled:          processingReached && m.exitCode == 130,
	}
}

func watchCtx(ctx context.Context) tea.Cmd {
	return func() tea.Msg {
		<-ctx.Done()
		return ctxCancelMsg{}
	}
}

func (m *tuiModel) Init() tea.Cmd {
	return tea.Batch(m.scanCmd(), watchCtx(m.ctx))
}

func (m *tuiModel) scanCmd() tea.Cmd {
	ctx := m.ctx
	rootDir := m.rootDir
	depth := m.depth
	ffprobePath := m.ffprobePath
	program := m.program
	return func() tea.Msg {
		files, issues, err := media.Scan(ctx, rootDir, depth, ffprobePath, func(done, total int) {
			if program != nil {
				program.Send(scanProgressMsg{done: done, total: total})
			}
		})
		return scanDoneMsg{files: files, issues: issues, err: err}
	}
}

func (m *tuiModel) executeJobCmd(index int) tea.Cmd {
	ctx := m.ctx
	job := m.jobs[index].job
	mode := m.mode
	outputRoot := m.outputRoot
	runner := m.runner
	return func() tea.Msg {
		err := runner.Execute(ctx, job, mode, outputRoot, nil)
		return jobDoneMsg{index: index, err: err}
	}
}

func (m *tuiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil
	case tea.KeyMsg:
		if msg.Type == tea.KeyCtrlC {
			return m.handleCancel()
		}
	case ctxCancelMsg:
		return m.handleCancel()
	}

	if m.stage == stageDone {
		return m, nil
	}

	switch m.stage {
	case stageScanning:
		return m.updateScanning(msg)
	case stageGroup:
		return m.updateGroup(msg)
	case stageMode:
		return m.updateMode(msg)
	case stageDestination:
		return m.updateDestination(msg)
	case stagePreview:
		return m.updatePreview(msg)
	case stageProcessing:
		return m.updateProcessing(msg)
	}
	return m, nil
}

func (m *tuiModel) handleCancel() (tea.Model, tea.Cmd) {
	if m.stage == stageDone {
		return m, nil
	}
	if m.cancel != nil {
		m.cancel()
	}
	m.cancelRequested = true
	if m.stage == stageProcessing && m.current >= 0 && m.current < len(m.jobs) &&
		m.jobs[m.current].status == jobRunning {
		return m, nil
	}
	m.exitCode = 130
	m.stage = stageDone
	m.quit = true
	return m, tea.Quit
}

func (m *tuiModel) cancelAtPrompt() (tea.Model, tea.Cmd) {
	m.cancelledAtPrompt = true
	m.exitCode = 0
	m.stage = stageDone
	m.quit = true
	return m, tea.Quit
}

func (m *tuiModel) nextSelectableGroup(from int) int {
	for i := from; i < len(m.groups); i++ {
		if len(m.groups[i].Audio)+len(m.groups[i].Subtitles) > 0 {
			return i
		}
	}
	return -1
}

func (m *tuiModel) updateScanning(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case scanProgressMsg:
		m.scanDone = msg.done
		m.scanTotal = msg.total
		return m, nil
	case scanDoneMsg:
		if m.cancelRequested || m.ctx.Err() != nil {
			m.exitCode = 130
			m.stage = stageDone
			m.quit = true
			return m, tea.Quit
		}
		if msg.err != nil {
			m.fatalErr = msg.err
			m.exitCode = 1
			m.stage = stageDone
			m.quit = true
			return m, tea.Quit
		}
		m.files = msg.files
		m.issues = msg.issues
		if len(m.files) == 0 {
			m.noMedia = true
			m.exitCode = 0
			if len(m.issues) > 0 {
				m.exitCode = 1
			}
			m.stage = stageDone
			m.quit = true
			return m, tea.Quit
		}
		m.groups = group.BuildGroups(m.files)
		if gi := m.nextSelectableGroup(0); gi >= 0 {
			m.groupIdx = gi
			m.cursor = 0
			m.stage = stageGroup
			return m, nil
		}
		m.nothingToDo = true
		m.exitCode = 0
		if len(m.issues) > 0 {
			m.exitCode = 1
		}
		m.stage = stageDone
		m.quit = true
		return m, tea.Quit
	}
	return m, nil
}

func (m *tuiModel) updateGroup(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	g := &m.groups[m.groupIdx]
	rows := len(g.Audio) + len(g.Subtitles)
	switch key.String() {
	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
		}
	case "down", "j":
		if rows > 0 && m.cursor < rows-1 {
			m.cursor++
		}
	case " ":
		if m.cursor < rows {
			if m.cursor < len(g.Audio) {
				g.KeepAudio[m.cursor] = !g.KeepAudio[m.cursor]
			} else {
				idx := m.cursor - len(g.Audio)
				if idx < len(g.KeepSubtitles) {
					g.KeepSubtitles[idx] = !g.KeepSubtitles[idx]
				}
			}
		}
	case "enter":
		return m.confirmGroup()
	case "esc":
		return m.cancelAtPrompt()
	}
	return m, nil
}

func (m *tuiModel) confirmGroup() (tea.Model, tea.Cmd) {
	if next := m.nextSelectableGroup(m.groupIdx + 1); next >= 0 {
		m.groupIdx = next
		m.cursor = 0
		return m, nil
	}
	jobs, _, _, _, _ := summarizePlan(m.files, m.groups)
	if len(jobs) == 0 {
		m.nothingToDo = true
		m.exitCode = 0
		if len(m.issues) > 0 {
			m.exitCode = 1
		}
		m.stage = stageDone
		m.quit = true
		return m, tea.Quit
	}
	m.modeCursor = 0
	m.stage = stageMode
	return m, nil
}

func (m *tuiModel) updateMode(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	switch key.String() {
	case "up", "k":
		if m.modeCursor > 0 {
			m.modeCursor--
		}
	case "down", "j":
		if m.modeCursor < 2 {
			m.modeCursor++
		}
	case "enter":
		m.mode = remux.Mode(m.modeCursor)
		if m.mode == remux.ModeCopy {
			m.defaultOutputRoot = filepath.Join(filepath.Dir(m.rootDir), filepath.Base(m.rootDir)+"-out")
			m.destInput = ""
			m.destErr = ""
			m.stage = stageDestination
			return m, nil
		}
		m.stage = stagePreview
		return m, nil
	case "esc":
		return m.cancelAtPrompt()
	}
	return m, nil
}

func (m *tuiModel) updateDestination(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	switch key.Type {
	case tea.KeyRunes:
		m.destInput += string(key.Runes)
		m.destErr = ""
	case tea.KeySpace:
		m.destInput += " "
		m.destErr = ""
	case tea.KeyBackspace, tea.KeyCtrlH:
		r := []rune(m.destInput)
		if len(r) > 0 {
			m.destInput = string(r[:len(r)-1])
		}
		m.destErr = ""
	case tea.KeyCtrlU:
		m.destInput = ""
		m.destErr = ""
	case tea.KeyEsc:
		return m.cancelAtPrompt()
	case tea.KeyEnter:
		dir, err := resolveOutputDir(m.rootDir, m.defaultOutputRoot, m.destInput)
		if err != nil {
			m.destErr = err.Error()
			return m, nil
		}
		m.outputRoot = dir
		m.destErr = ""
		m.stage = stagePreview
		return m, nil
	}
	return m, nil
}

func (m *tuiModel) updatePreview(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	switch key.String() {
	case "y", "Y":
		return m.startProcessing()
	case "n", "N", "enter", "esc":
		return m.cancelAtPrompt()
	}
	return m, nil
}

func (m *tuiModel) startProcessing() (tea.Model, tea.Cmd) {
	if m.mode == remux.ModeCopy {
		if err := os.MkdirAll(m.outputRoot, 0o755); err != nil {
			m.fatalErr = fmt.Errorf("create output directory: %w", err)
			m.exitCode = 1
			m.stage = stageDone
			m.quit = true
			return m, tea.Quit
		}
	}
	jobs, _, _, unchanged, _ := summarizePlan(m.files, m.groups)
	m.jobs = make([]jobView, len(jobs))
	for i, j := range jobs {
		m.jobs[i] = jobView{job: j, status: jobPending}
	}
	m.unchanged = unchanged
	m.processed = 0
	m.failed = 0
	m.current = 0
	if len(m.jobs) > 0 {
		m.jobs[0].status = jobRunning
	}
	m.stage = stageProcessing
	if len(m.jobs) == 0 {
		m.exitCode = 0
		m.stage = stageDone
		m.quit = true
		return m, tea.Quit
	}
	return m, m.executeJobCmd(0)
}

func (m *tuiModel) updateProcessing(msg tea.Msg) (tea.Model, tea.Cmd) {
	done, ok := msg.(jobDoneMsg)
	if !ok {
		return m, nil
	}
	canceled := m.cancelRequested || m.ctx.Err() != nil || errors.Is(done.err, context.Canceled)
	if canceled {
		m.current = -1
		m.exitCode = 130
		m.stage = stageDone
		m.quit = true
		return m, tea.Quit
	}
	if done.err != nil {
		m.jobs[done.index].status = jobFailed
		m.jobs[done.index].err = done.err
		m.jobErrs = append(m.jobErrs, jobError{
			relPath: m.jobs[done.index].job.RelPath,
			err:     done.err,
		})
		m.failed++
	} else {
		m.jobs[done.index].status = jobDone
		m.processed++
	}
	if done.index == len(m.jobs)-1 {
		m.exitCode = 0
		if m.failed > 0 || len(m.issues) > 0 {
			m.exitCode = 1
		}
		m.stage = stageDone
		m.quit = true
		return m, tea.Quit
	}
	if m.cancelRequested || m.ctx.Err() != nil {
		m.current = -1
		m.exitCode = 130
		m.stage = stageDone
		m.quit = true
		return m, tea.Quit
	}
	m.current = done.index + 1
	m.jobs[m.current].status = jobRunning
	return m, m.executeJobCmd(m.current)
}

func (m *tuiModel) windowSize() (width, height int) {
	width, height = m.width, m.height
	if width <= 0 {
		width = 80
	}
	if height <= 0 {
		height = 24
	}
	return width, height
}

func (m *tuiModel) contentWidth() int {
	width, _ := m.windowSize()
	w := width - 4
	if w > 88 {
		w = 88
	}
	if w < 1 {
		w = 1
	}
	return w
}

func (m *tuiModel) frame(lines []string) string {
	width, height := m.windowSize()
	if len(lines) > height {
		lines = lines[:height]
	}
	cw := m.contentWidth()
	style := lipgloss.NewStyle().Width(cw).MaxWidth(cw)
	rendered := make([]string, len(lines))
	for i, line := range lines {
		rendered[i] = style.Render(line)
	}
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Top, strings.Join(rendered, "\n"))
}

func truncateMiddle(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	r := []rune(s)
	keep := max - 1
	front := keep / 2
	back := keep - front
	if front+back >= len(r) {
		return s
	}
	return string(r[:front]) + "…" + string(r[len(r)-back:])
}

func windowAround(cursor, total, avail int) (start, end int) {
	if avail < 1 {
		avail = 1
	}
	if total <= avail {
		return 0, total
	}
	start = cursor - avail/2
	if start < 0 {
		start = 0
	}
	if start > total-avail {
		start = total - avail
	}
	return start, start + avail
}

func (m *tuiModel) View() string {
	switch m.stage {
	case stageScanning:
		return m.viewScanning()
	case stageGroup:
		return m.viewGroup()
	case stageMode:
		return m.viewMode()
	case stageDestination:
		return m.viewDestination()
	case stagePreview:
		return m.viewPreview()
	case stageProcessing:
		return m.viewProcessing()
	default:
		return ""
	}
}

func (m *tuiModel) viewScanning() string {
	cw := m.contentWidth()
	pathAvail := cw - len("Scanning ")
	if pathAvail < 1 {
		pathAvail = 1
	}
	lines := []string{
		titleStyle.Render("tracktrim"),
		"Scanning " + truncateMiddle(m.rootDir, pathAvail),
	}
	if m.scanTotal > 0 {
		text := fmt.Sprintf(" %d/%d", m.scanDone, m.scanTotal)
		barWidth := cw - len(text) - 1
		if barWidth < 1 {
			barWidth = 1
		}
		lines = append(lines,
			progressBar(float64(m.scanDone)/float64(m.scanTotal), barWidth)+text,
		)
	} else {
		lines = append(lines, dimStyle.Render("Discovering media files…"))
	}
	return m.frame(lines)
}

func (m *tuiModel) trackRow(rowIdx, num int, kept bool, s media.Stream) string {
	focused := rowIdx == m.cursor
	prefix := "  "
	if focused {
		prefix = "▸ "
	}
	text := fmt.Sprintf(" %d. %s", num+1, formatStream(s))
	if !focused {
		box := dimStyle.Render("[ ]")
		if kept {
			box = selectedStyle.Render("[x]")
		}
		return prefix + box + text
	}
	box := dimStyle.Reverse(true).Render("[ ]")
	if kept {
		box = selectedStyle.Reverse(true).Render("[x]")
	}
	return cursorStyle.Render(prefix) + box + cursorStyle.Render(text)
}

func (m *tuiModel) viewGroup() string {
	g := m.groups[m.groupIdx]
	cw := m.contentWidth()
	lines := []string{
		titleStyle.Render("tracktrim") + " · " + titleStyle.Render(g.ID),
		dimStyle.Render(groupFileSummary(g)),
		dimStyle.Render(strings.Repeat("─", cw)),
	}
	aRows := len(g.Audio)
	sRows := len(g.Subtitles)
	total := aRows + sRows

	fixed := 9
	if aRows == 0 {
		fixed++
	}
	if sRows == 0 {
		fixed++
	}
	_, height := m.windowSize()
	avail := height - fixed
	start, end := windowAround(m.cursor, total, avail)

	lines = append(lines, audioStyle.Render("Audio"))
	if aRows == 0 {
		lines = append(lines, dimStyle.Render("  (none)"))
	} else {
		for i := 0; i < aRows; i++ {
			if i >= start && i < end {
				lines = append(lines, m.trackRow(i, i, g.KeepAudio[i], g.Audio[i]))
			}
		}
	}
	lines = append(lines, dimStyle.Render(strings.Repeat("─", cw)), subtitleStyle.Render("Subtitles"))
	if sRows == 0 {
		lines = append(lines, dimStyle.Render("  (none)"))
	} else {
		for i := 0; i < sRows; i++ {
			rowIdx := aRows + i
			if rowIdx >= start && rowIdx < end {
				lines = append(lines, m.trackRow(rowIdx, i, g.KeepSubtitles[i], g.Subtitles[i]))
			}
		}
	}
	lines = append(lines,
		dimStyle.Render(strings.Repeat("─", cw)),
		dimStyle.Render("↑/↓ move · space toggle · enter confirm · esc cancel"),
		dimStyle.Render("Tracks left unchecked are removed; none checked removes all tracks of that type."),
	)
	return m.frame(lines)
}

func (m *tuiModel) viewMode() string {
	cw := m.contentWidth()
	lines := []string{
		titleStyle.Render("tracktrim") + " · " + titleStyle.Render("Output mode"),
		dimStyle.Render(strings.Repeat("─", cw)),
	}
	for i := 0; i < 3; i++ {
		text := fmt.Sprintf(" %d. %s", i+1, modeLabels[i])
		var row string
		if i == m.modeCursor {
			row = radioOnStyle.Reverse(true).Render("●") + cursorStyle.Render(text)
		} else {
			row = radioOffStyle.Render("○") + text
		}
		lines = append(lines, row)
	}
	lines = append(lines,
		dimStyle.Render(strings.Repeat("─", cw)),
		dimStyle.Render("↑/↓ move · enter confirm · esc cancel"),
	)
	return m.frame(lines)
}

func (m *tuiModel) viewDestination() string {
	cw := m.contentWidth()
	input := m.destInput
	if input == "" {
		input = dimStyle.Render(m.defaultOutputRoot)
	}
	lines := []string{
		titleStyle.Render("tracktrim") + " · " + titleStyle.Render("Destination directory"),
		dimStyle.Render(strings.Repeat("─", cw)),
		"Destination directory",
		"> " + input + "▏",
	}
	if m.destErr != "" {
		lines = append(lines, errorStyle.Render(m.destErr))
	}
	lines = append(lines,
		dimStyle.Render(strings.Repeat("─", cw)),
		dimStyle.Render("Enter accept · empty uses default · Ctrl+U clear · esc cancel"),
	)
	return m.frame(lines)
}

func (m *tuiModel) viewPreview() string {
	cw := m.contentWidth()
	jobs, removedAudio, removedSubtitles, unchanged, losingAllAudio := summarizePlan(m.files, m.groups)
	lines := []string{
		titleStyle.Render("tracktrim") + " · " + titleStyle.Render("Preview"),
		dimStyle.Render(strings.Repeat("─", cw)),
		fmt.Sprintf("%s: %d", labelFiles, len(jobs)),
		fmt.Sprintf("%s: %d", labelUnchanged, unchanged),
		fmt.Sprintf("%s: %d", labelRemoveAudio, removedAudio),
		fmt.Sprintf("%s: %d", labelRemoveSubs, removedSubtitles),
		fmt.Sprintf("%s: %s", labelMode, modeLabels[m.mode]),
	}
	if m.mode == remux.ModeCopy {
		lines = append(lines, fmt.Sprintf("%s: %s", labelOutputDir, m.outputRoot))
	}
	if losingAllAudio > 0 {
		lines = append(lines, warningStyle.Render(allAudioWarning(losingAllAudio)))
	}
	lines = append(lines,
		dimStyle.Render(strings.Repeat("─", cw)),
		dimStyle.Render("y proceed · n / esc cancel"),
	)
	return m.frame(lines)
}

func (m *tuiModel) statusLine(j jobView) string {
	switch j.status {
	case jobRunning:
		return titleStyle.Render("▶ " + j.job.RelPath)
	case jobDone:
		return successStyle.Render("✓ " + j.job.RelPath)
	case jobFailed:
		return errorStyle.Render("✗ " + j.job.RelPath)
	default:
		return dimStyle.Render("· " + j.job.RelPath)
	}
}

func (m *tuiModel) viewProcessing() string {
	cw := m.contentWidth()
	total := len(m.jobs)
	finished := m.processed + m.failed
	fraction := 0.0
	if total > 0 {
		fraction = float64(finished) / float64(total)
	}
	countText := fmt.Sprintf(" %d/%d files", finished, total)
	barWidth := cw - len(countText) - 1
	if barWidth < 1 {
		barWidth = 1
	}
	lines := []string{
		titleStyle.Render("tracktrim") + " · " + titleStyle.Render("Processing"),
		dimStyle.Render(strings.Repeat("─", cw)),
		progressBar(fraction, barWidth) + countText,
	}
	if m.cancelRequested {
		lines = append(lines, titleStyle.Render("▶ ")+warningStyle.Render("Cancelling…"))
	} else if m.current >= 0 && m.current < total {
		lines = append(lines, titleStyle.Render("▶ ")+m.jobs[m.current].job.RelPath)
	} else {
		lines = append(lines, "")
	}

	_, height := m.windowSize()
	avail := height - 5
	start, end := windowAround(m.current, total, avail)
	for i := start; i < end; i++ {
		lines = append(lines, m.statusLine(m.jobs[i]))
	}
	lines = append(lines, dimStyle.Render("Ctrl-C cancel"))
	return m.frame(lines)
}
