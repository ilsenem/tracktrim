package cli

import (
	"context"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"tracktrim/internal/group"
	"tracktrim/internal/media"
	"tracktrim/internal/remux"
)

var ansiRE = regexp.MustCompile("\x1b\\[[0-9;]*m")

func stripANSI(s string) string {
	return ansiRE.ReplaceAllString(s, "")
}

func tuiFixtureData() ([]media.File, []group.Group) {
	video := media.Stream{Index: 0, CodecType: "video", CodecName: "h264"}
	audio1 := media.Stream{
		Index: 1, CodecType: "audio", CodecName: "aac", Profile: "LC",
		Channels: 2, ChannelLayout: "stereo", SampleRate: 48000,
		Language: "eng", Title: "Main",
	}
	audio2 := media.Stream{
		Index: 2, CodecType: "audio", CodecName: "aac", Profile: "LC",
		Channels: 2, ChannelLayout: "stereo", SampleRate: 48000,
		Language: "rus", Title: "Russian",
	}
	sub1 := media.Stream{Index: 3, CodecType: "subtitle", CodecName: "subrip", Language: "eng"}
	f := media.File{
		Path:      "/media/a.mkv",
		RelPath:   "a.mkv",
		Size:      100,
		Duration:  2,
		MtimeNS:   1,
		FileMode:  0o644,
		Streams:   []media.Stream{video, audio1, audio2, sub1},
		Audio:     []media.Stream{audio1, audio2},
		Subtitles: []media.Stream{sub1},
	}
	files := []media.File{f}
	return files, group.BuildGroups(files)
}

func newTUIModel(t *testing.T, files []media.File, groups []group.Group, stage stage) *tuiModel {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return &tuiModel{
		ctx:     ctx,
		cancel:  cancel,
		rootDir: filepath.Join(t.TempDir(), "media"),
		files:   files,
		groups:  groups,
		stage:   stage,
		width:   80,
		height:  24,
	}
}

func sendMsg(t *testing.T, m *tuiModel, msg tea.Msg) tea.Cmd {
	t.Helper()
	_, cmd := m.Update(msg)
	return cmd
}

func keyRune(r rune) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}
}

func TestProgressBar(t *testing.T) {
	got := stripANSI(progressBar(2.0/3.0, 30))
	want := strings.Repeat("█", 20) + strings.Repeat("░", 10)
	if got != want {
		t.Errorf("progressBar(2/3, 30) = %q, want %q", got, want)
	}
}

func TestTUIGroupScreenSelection(t *testing.T) {
	files, groups := tuiFixtureData()
	m := newTUIModel(t, files, groups, stageGroup)

	view := stripANSI(m.View())
	for _, want := range []string{"Group 1", "Audio", "Subtitles"} {
		if !strings.Contains(view, want) {
			t.Errorf("group view missing %q:\n%s", want, view)
		}
	}
	if got := strings.Count(view, "[ ]"); got != 3 {
		t.Errorf("unchecked checkboxes = %d, want 3:\n%s", got, view)
	}
	if got := strings.Count(view, "[x]"); got != 0 {
		t.Errorf("checked checkboxes = %d, want 0:\n%s", got, view)
	}

	sendMsg(t, m, tea.KeyMsg{Type: tea.KeyDown})
	sendMsg(t, m, tea.KeyMsg{Type: tea.KeySpace})
	sendMsg(t, m, tea.KeyMsg{Type: tea.KeyDown})
	sendMsg(t, m, tea.KeyMsg{Type: tea.KeySpace})
	sendMsg(t, m, tea.KeyMsg{Type: tea.KeyEnter})

	if m.stage != stageMode {
		t.Fatalf("stage = %v, want stageMode", m.stage)
	}
	if !reflect.DeepEqual(m.groups[0].KeepAudio, []bool{false, true}) {
		t.Errorf("KeepAudio = %v, want [false true]", m.groups[0].KeepAudio)
	}
	if !reflect.DeepEqual(m.groups[0].KeepSubtitles, []bool{true}) {
		t.Errorf("KeepSubtitles = %v, want [true]", m.groups[0].KeepSubtitles)
	}
}

func TestTUIGroupEmptySelectionRemovesAll(t *testing.T) {
	files, groups := tuiFixtureData()
	m := newTUIModel(t, files, groups, stageGroup)

	sendMsg(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.stage != stageMode {
		t.Fatalf("stage after group confirm = %v, want stageMode", m.stage)
	}
	sendMsg(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.stage != stageDestination {
		t.Fatalf("stage after mode confirm = %v, want stageDestination", m.stage)
	}
	sendMsg(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.stage != stagePreview {
		t.Fatalf("stage after destination = %v, want stagePreview", m.stage)
	}

	view := stripANSI(m.View())
	if !strings.Contains(view, "Warning: 1 file(s) will lose all audio tracks.") {
		t.Errorf("preview view missing all-audio warning:\n%s", view)
	}

	jobs := group.BuildJobs(m.groups)
	if len(jobs) != 1 {
		t.Fatalf("jobs = %d, want 1", len(jobs))
	}
	if jobs[0].RemovedAudio != len(m.groups[0].Audio) {
		t.Errorf("RemovedAudio = %d, want %d", jobs[0].RemovedAudio, len(m.groups[0].Audio))
	}
	if jobs[0].RemovedSubtitles != len(m.groups[0].Subtitles) {
		t.Errorf("RemovedSubtitles = %d, want %d", jobs[0].RemovedSubtitles, len(m.groups[0].Subtitles))
	}
}

func TestTUIGroupNavigationAndCancel(t *testing.T) {
	files, groups := tuiFixtureData()
	m := newTUIModel(t, files, groups, stageGroup)

	sendMsg(t, m, tea.KeyMsg{Type: tea.KeyUp})
	sendMsg(t, m, keyRune('k'))
	if m.cursor != 0 {
		t.Errorf("cursor after up/k at top = %d, want 0", m.cursor)
	}
	sendMsg(t, m, tea.KeyMsg{Type: tea.KeyDown})
	sendMsg(t, m, keyRune('j'))
	if m.cursor != 2 {
		t.Errorf("cursor after down/j = %d, want 2", m.cursor)
	}
	sendMsg(t, m, tea.KeyMsg{Type: tea.KeyDown})
	sendMsg(t, m, keyRune('j'))
	if m.cursor != 2 {
		t.Errorf("cursor after down/j at bottom = %d, want 2", m.cursor)
	}
	sendMsg(t, m, tea.KeyMsg{Type: tea.KeyUp})
	sendMsg(t, m, keyRune('k'))
	if m.cursor != 0 {
		t.Errorf("cursor after up/k = %d, want 0", m.cursor)
	}

	sendMsg(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if !m.cancelledAtPrompt {
		t.Error("cancelledAtPrompt = false, want true")
	}
	if m.exitCode != 0 {
		t.Errorf("exitCode = %d, want 0", m.exitCode)
	}
	if m.stage != stageDone {
		t.Errorf("stage = %v, want stageDone", m.stage)
	}
}

func TestTUIModeAndDestination(t *testing.T) {
	files, groups := tuiFixtureData()
	m := newTUIModel(t, files, groups, stageMode)

	sendMsg(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.stage != stageDestination {
		t.Fatalf("stage after copy mode = %v, want stageDestination", m.stage)
	}
	defaultOut := filepath.Join(filepath.Dir(m.rootDir), filepath.Base(m.rootDir)+"-out")
	if m.defaultOutputRoot != defaultOut {
		t.Errorf("defaultOutputRoot = %q, want %q", m.defaultOutputRoot, defaultOut)
	}
	sendMsg(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.stage != stagePreview {
		t.Fatalf("stage after empty destination = %v, want stagePreview", m.stage)
	}
	if m.outputRoot != defaultOut {
		t.Errorf("outputRoot = %q, want %q", m.outputRoot, defaultOut)
	}

	rootModel := newTUIModel(t, files, groups, stageDestination)
	rootModel.mode = remux.ModeCopy
	rootModel.defaultOutputRoot = defaultOut
	rootModel.destInput = rootModel.rootDir
	sendMsg(t, rootModel, tea.KeyMsg{Type: tea.KeyEnter})
	if rootModel.stage != stageDestination {
		t.Fatalf("stage with root destination = %v, want stageDestination", rootModel.stage)
	}
	if rootModel.destErr == "" {
		t.Error("destErr is empty for source directory destination")
	}

	validDir := filepath.Join(t.TempDir(), "out")
	sendMsg(t, rootModel, tea.KeyMsg{Type: tea.KeyCtrlU})
	sendMsg(t, rootModel, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(validDir)})
	sendMsg(t, rootModel, tea.KeyMsg{Type: tea.KeyEnter})
	if rootModel.stage != stagePreview {
		t.Fatalf("stage after valid destination = %v, want stagePreview", rootModel.stage)
	}
	if rootModel.outputRoot != filepath.Clean(validDir) {
		t.Errorf("outputRoot = %q, want %q", rootModel.outputRoot, filepath.Clean(validDir))
	}
}

func TestTUIProcessingView(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := &tuiModel{
		ctx:     ctx,
		cancel:  cancel,
		stage:   stageProcessing,
		width:   80,
		height:  24,
		current: 2,
		jobs: []jobView{
			{job: group.Job{RelPath: "a.mkv"}, status: jobDone},
			{job: group.Job{RelPath: "b.mkv"}, status: jobDone},
			{job: group.Job{RelPath: "c.mkv"}, status: jobRunning},
		},
		processed: 2,
	}
	raw := m.View()
	if strings.Contains(raw, "%") {
		t.Errorf("processing view contains percent sign:\n%s", raw)
	}
	view := stripANSI(raw)
	if !strings.Contains(view, "2/3 files") {
		t.Errorf("processing view missing progress count:\n%s", view)
	}
}

func TestTUICancelDuringProcessing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := &tuiModel{
		ctx:     ctx,
		cancel:  cancel,
		stage:   stageProcessing,
		width:   80,
		height:  24,
		current: 0,
		jobs: []jobView{
			{job: group.Job{RelPath: "a.mkv"}, status: jobRunning},
		},
	}
	sendMsg(t, m, tea.KeyMsg{Type: tea.KeyCtrlC})
	if !m.cancelRequested {
		t.Error("cancelRequested = false, want true")
	}
	if m.stage != stageProcessing {
		t.Fatalf("stage after Ctrl-C with running job = %v, want stageProcessing", m.stage)
	}
	if m.exitCode == 130 {
		t.Error("exitCode set to 130 before running job finished")
	}

	sendMsg(t, m, jobDoneMsg{index: 0, err: context.Canceled})
	if m.stage != stageDone {
		t.Fatalf("stage after canceled job = %v, want stageDone", m.stage)
	}
	if m.exitCode != 130 {
		t.Errorf("exitCode = %d, want 130", m.exitCode)
	}
	if m.processed != 0 || m.failed != 0 {
		t.Errorf("processed/failed = %d/%d, want 0/0", m.processed, m.failed)
	}
}

func TestTUIPreviewKeys(t *testing.T) {
	cases := []struct {
		name       string
		key        tea.KeyMsg
		processing bool
	}{
		{name: "y proceeds", key: keyRune('y'), processing: true},
		{name: "n cancels", key: keyRune('n')},
		{name: "enter cancels", key: tea.KeyMsg{Type: tea.KeyEnter}},
		{name: "esc cancels", key: tea.KeyMsg{Type: tea.KeyEsc}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files, groups := tuiFixtureData()
			m := newTUIModel(t, files, groups, stagePreview)
			m.mode = remux.ModeCopy
			m.outputRoot = filepath.Join(t.TempDir(), "out")

			sendMsg(t, m, tc.key)

			if tc.processing {
				if m.stage != stageProcessing {
					t.Fatalf("stage = %v, want stageProcessing", m.stage)
				}
				if len(m.jobs) != 1 {
					t.Fatalf("jobs = %d, want 1", len(m.jobs))
				}
				if m.current != 0 || m.jobs[0].status != jobRunning {
					t.Errorf("current/status = %d/%v, want 0/jobRunning", m.current, m.jobs[0].status)
				}
				return
			}
			if m.stage != stageDone {
				t.Fatalf("stage = %v, want stageDone", m.stage)
			}
			if !m.cancelledAtPrompt {
				t.Error("cancelledAtPrompt = false, want true")
			}
			if m.exitCode != 0 {
				t.Errorf("exitCode = %d, want 0", m.exitCode)
			}
		})
	}
}
