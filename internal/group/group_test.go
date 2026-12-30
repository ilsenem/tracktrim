package group

import (
	"io/fs"
	"reflect"
	"strconv"
	"testing"

	"tracktrim/internal/media"
)

func videoStream(index int) media.Stream {
	return media.Stream{Index: index, CodecType: "video", CodecName: "h264"}
}

func audioStream(index int, language, title string, dispositions ...string) media.Stream {
	return media.Stream{
		Index:         index,
		CodecType:     "audio",
		CodecName:     "aac",
		Profile:       "LC",
		Channels:      2,
		ChannelLayout: "stereo",
		SampleRate:    48000,
		Language:      language,
		Title:         title,
		Dispositions:  dispositions,
	}
}

func subtitleStream(index int, language string, dispositions ...string) media.Stream {
	return media.Stream{
		Index:        index,
		CodecType:    "subtitle",
		CodecName:    "subrip",
		Language:     language,
		Dispositions: dispositions,
	}
}

func attachmentStream(index int) media.Stream {
	return media.Stream{Index: index, CodecType: "attachment", CodecName: "ttf"}
}

func dataStream(index int) media.Stream {
	return media.Stream{Index: index, CodecType: "data", CodecName: "bin_data"}
}

func makeFile(rel string, streams []media.Stream) media.File {
	f := media.File{
		Path:     "/root/" + rel,
		RelPath:  rel,
		Streams:  streams,
		Duration: 2.0,
		Size:     1234,
		MtimeNS:  42,
		FileMode: 0o640,
	}
	for _, s := range streams {
		switch s.CodecType {
		case "audio":
			f.Audio = append(f.Audio, s)
		case "subtitle":
			f.Subtitles = append(f.Subtitles, s)
		}
	}
	return f
}

func TestBuildGroupsSameKeyDifferentIndicesAndAttachments(t *testing.T) {
	f1 := makeFile("a.mkv", []media.Stream{
		videoStream(0),
		audioStream(1, "eng", "Main", "default"),
		audioStream(2, "rus", "Russian"),
		subtitleStream(3, "eng"),
		attachmentStream(4),
	})
	f2 := makeFile("b.mkv", []media.Stream{
		videoStream(0),
		attachmentStream(1),
		audioStream(2, "eng", "Main", "default"),
		audioStream(3, "rus", "Russian"),
		subtitleStream(4, "eng"),
	})
	f3 := makeFile("c.mkv", []media.Stream{videoStream(0)})

	groups := BuildGroups([]media.File{f1, f2, f3})
	if len(groups) != 2 {
		t.Fatalf("groups len = %d, want 2", len(groups))
	}
	g1 := groups[0]
	if g1.ID != "Group 1" || len(g1.Files) != 2 {
		t.Fatalf("first group = %s with %d files, want Group 1 with 2", g1.ID, len(g1.Files))
	}
	if g1.Files[0].RelPath != "a.mkv" || g1.Files[1].RelPath != "b.mkv" {
		t.Errorf("group files = %q, %q", g1.Files[0].RelPath, g1.Files[1].RelPath)
	}
	if len(g1.Audio) != 2 || len(g1.Subtitles) != 1 {
		t.Errorf("group tracks = %d audio, %d subtitles", len(g1.Audio), len(g1.Subtitles))
	}
	if !reflect.DeepEqual(g1.KeepAudio, []bool{false, false}) || !reflect.DeepEqual(g1.KeepSubtitles, []bool{false}) {
		t.Errorf("keep defaults = %v / %v", g1.KeepAudio, g1.KeepSubtitles)
	}
	g2 := groups[1]
	if g2.ID != "Group 2" || len(g2.Files) != 1 || g2.Files[0].RelPath != "c.mkv" {
		t.Fatalf("second group = %+v", g2)
	}
	if len(g2.Audio) != 0 || len(g2.Subtitles) != 0 || len(g2.KeepAudio) != 0 || len(g2.KeepSubtitles) != 0 {
		t.Errorf("empty group should have no tracks: %+v", g2)
	}
}

func TestBuildGroupsDifferentTrackProperties(t *testing.T) {
	files := []media.File{
		makeFile("base.mkv", []media.Stream{
			videoStream(0),
			audioStream(1, "eng", "Main", "default"),
			subtitleStream(2, "eng"),
		}),
		makeFile("title.mkv", []media.Stream{
			videoStream(0),
			audioStream(1, "eng", "Other", "default"),
			subtitleStream(2, "eng"),
		}),
		makeFile("language.mkv", []media.Stream{
			videoStream(0),
			audioStream(1, "rus", "Main", "default"),
			subtitleStream(2, "eng"),
		}),
		makeFile("audio-flags.mkv", []media.Stream{
			videoStream(0),
			audioStream(1, "eng", "Main"),
			subtitleStream(2, "eng"),
		}),
		makeFile("sub-flags.mkv", []media.Stream{
			videoStream(0),
			audioStream(1, "eng", "Main", "default"),
			subtitleStream(2, "eng", "forced"),
		}),
	}
	groups := BuildGroups(files)
	if len(groups) != len(files) {
		t.Fatalf("groups len = %d, want %d distinct groups", len(groups), len(files))
	}
	for _, g := range groups {
		if len(g.Files) != 1 {
			t.Errorf("group %s has %d files, want 1", g.ID, len(g.Files))
		}
	}
}

func TestBuildGroupsSortingAndIDs(t *testing.T) {
	mk := func(rel, title string) media.File {
		return makeFile(rel, []media.Stream{
			videoStream(0),
			audioStream(1, "eng", title),
		})
	}
	files := []media.File{
		mk("z1.mkv", "z"),
		mk("a1.mkv", "a"),
		mk("b1.mkv", "b"),
		mk("a2.mkv", "a"),
		mk("b2.mkv", "b"),
		mk("a3.mkv", "a"),
	}
	groups := BuildGroups(files)
	if len(groups) != 3 {
		t.Fatalf("groups len = %d, want 3", len(groups))
	}
	if len(groups[0].Files) != 3 || len(groups[1].Files) != 2 || len(groups[2].Files) != 1 {
		t.Fatalf("group sizes = %d,%d,%d", len(groups[0].Files), len(groups[1].Files), len(groups[2].Files))
	}
	keyA := encodeGroupKey(groups[0].Audio, groups[0].Subtitles)
	keyB := encodeGroupKey(groups[1].Audio, groups[1].Subtitles)
	keyZ := encodeGroupKey(groups[2].Audio, groups[2].Subtitles)
	if groups[0].Audio[0].Title != "a" {
		t.Errorf("largest group title = %q, want a", groups[0].Audio[0].Title)
	}
	if len(groups[1].Files) == len(groups[2].Files) && len(groups[1].Files) != 3 {
		// tie ordering by group key: a/b/z sizes are distinct here, but verify keys
		// are mutually distinct so grouping is deterministic.
		if keyA == keyB || keyB == keyZ || keyA == keyZ {
			t.Errorf("group keys should differ")
		}
	}
	for i, g := range groups {
		wantID := "Group " + strconv.Itoa(i+1)
		if g.ID != wantID {
			t.Errorf("groups[%d].ID = %q, want %q", i, g.ID, wantID)
		}
	}
}

func TestBuildGroupsTieBreakByKey(t *testing.T) {
	mk := func(rel, title string) media.File {
		return makeFile(rel, []media.Stream{
			videoStream(0),
			audioStream(1, "eng", title),
		})
	}
	groups := BuildGroups([]media.File{mk("z.mkv", "z"), mk("a.mkv", "a"), mk("m.mkv", "m")})
	if len(groups) != 3 {
		t.Fatalf("groups len = %d, want 3", len(groups))
	}
	for i := 1; i < len(groups); i++ {
		prevKey := encodeGroupKey(groups[i-1].Audio, groups[i-1].Subtitles)
		curKey := encodeGroupKey(groups[i].Audio, groups[i].Subtitles)
		if prevKey >= curKey {
			t.Errorf("tie groups not sorted by key at %d", i)
		}
	}
}

func TestBuildJobsRemovesExactSelectedStreams(t *testing.T) {
	streams1 := []media.Stream{
		videoStream(0),
		audioStream(1, "eng", "Main", "default"),
		audioStream(2, "rus", "Russian"),
		subtitleStream(3, "eng"),
		subtitleStream(4, "rus", "forced"),
		attachmentStream(5),
		dataStream(6),
	}
	streams2 := []media.Stream{
		videoStream(0),
		attachmentStream(1),
		audioStream(2, "eng", "Main", "default"),
		audioStream(3, "rus", "Russian"),
		subtitleStream(4, "eng"),
		subtitleStream(5, "rus", "forced"),
		dataStream(6),
	}
	f1 := makeFile("b.mkv", streams1)
	f1.Size = 111
	f1.Duration = 3.5
	f1.MtimeNS = 999
	f1.FileMode = 0o600
	f2 := makeFile("a.mkv", streams2)
	f3 := makeFile("kept.mkv", []media.Stream{
		videoStream(0),
		audioStream(1, "jpn", "JP"),
	})
	f4 := makeFile("video-only.mkv", []media.Stream{videoStream(0)})

	groups := BuildGroups([]media.File{f1, f2, f3, f4})
	for i := range groups {
		switch groups[i].Files[0].RelPath {
		case "b.mkv", "a.mkv":
			groups[i].KeepAudio = []bool{false, true}
			groups[i].KeepSubtitles = []bool{false, false}
		case "kept.mkv":
			groups[i].KeepAudio = []bool{true}
		}
	}

	jobs := BuildJobs(groups)
	if len(jobs) != 2 {
		t.Fatalf("jobs len = %d, want 2 (unchanged files excluded)", len(jobs))
	}
	if jobs[0].RelPath != "a.mkv" || jobs[1].RelPath != "b.mkv" {
		t.Fatalf("jobs not sorted by RelPath: %q, %q", jobs[0].RelPath, jobs[1].RelPath)
	}

	wantIndicesA := []int{0, 1, 3, 6}
	assertKeptIndices(t, jobs[0], wantIndicesA)
	if jobs[0].RemovedAudio != 1 || jobs[0].RemovedSubtitles != 2 {
		t.Errorf("job a counts = audio %d, subs %d", jobs[0].RemovedAudio, jobs[0].RemovedSubtitles)
	}

	wantIndicesB := []int{0, 2, 5, 6}
	assertKeptIndices(t, jobs[1], wantIndicesB)
	if jobs[1].RemovedAudio != 1 || jobs[1].RemovedSubtitles != 2 {
		t.Errorf("job b counts = audio %d, subs %d", jobs[1].RemovedAudio, jobs[1].RemovedSubtitles)
	}
	if jobs[1].Source != f1.Path || jobs[1].Size != 111 || jobs[1].Duration != 3.5 ||
		jobs[1].MtimeNS != 999 || jobs[1].FileMode != fs.FileMode(0o600) {
		t.Errorf("job b metadata not copied: %+v", jobs[1])
	}
}

func assertKeptIndices(t *testing.T, job Job, want []int) {
	t.Helper()
	got := make([]int, len(job.KeptStreams))
	for i, s := range job.KeptStreams {
		got[i] = s.Index
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("job %s kept stream indices = %v, want %v", job.RelPath, got, want)
	}
}

func TestBuildJobsEmptySelections(t *testing.T) {
	f := makeFile("a.mkv", []media.Stream{videoStream(0), attachmentStream(1)})
	groups := BuildGroups([]media.File{f})
	if len(groups) != 1 {
		t.Fatalf("groups len = %d", len(groups))
	}
	if jobs := BuildJobs(groups); len(jobs) != 0 {
		t.Errorf("jobs = %+v, want none", jobs)
	}
}

func TestBuildJobsLengthMismatchPanics(t *testing.T) {
	newGroups := func() []Group {
		f := makeFile("a.mkv", []media.Stream{
			videoStream(0),
			audioStream(1, "eng", "Main"),
			subtitleStream(2, "eng"),
		})
		return BuildGroups([]media.File{f})
	}

	t.Run("audio", func(t *testing.T) {
		groups := newGroups()
		groups[0].KeepAudio = []bool{}
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic for audio length mismatch")
			}
		}()
		BuildJobs(groups)
	})
	t.Run("subtitles", func(t *testing.T) {
		groups := newGroups()
		groups[0].KeepSubtitles = []bool{true, false}
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic for subtitle length mismatch")
			}
		}()
		BuildJobs(groups)
	})
}

func TestCountFilesLosingAllAudio(t *testing.T) {
	groups := []Group{
		{Audio: []media.Stream{{Index: 1}, {Index: 2}}, Files: []media.File{{}, {}}, KeepAudio: []bool{false, false}},
		{Audio: []media.Stream{{Index: 1}}, Files: []media.File{{}}, KeepAudio: []bool{true}},
		{Files: []media.File{{}, {}, {}}},
		{Audio: []media.Stream{{Index: 1}}, Files: []media.File{{}}, KeepAudio: []bool{false}},
	}
	if got := CountFilesLosingAllAudio(groups); got != 3 {
		t.Errorf("CountFilesLosingAllAudio = %d, want 3", got)
	}
}
