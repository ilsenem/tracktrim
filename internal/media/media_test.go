package media

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

func writeTestFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func candidateRelPaths(cands []Candidate) []string {
	out := make([]string, len(cands))
	for i, c := range cands {
		out[i] = c.RelPath
	}
	return out
}

func TestPathDepth(t *testing.T) {
	cases := []struct {
		rel  string
		want int
	}{
		{"file.mkv", 0},
		{"sub/file.mkv", 1},
		{"sub/deep/file.mkv", 2},
		{"a/b/c/d/file.mkv", 4},
	}
	for _, tc := range cases {
		if got := pathDepth(tc.rel); got != tc.want {
			t.Errorf("pathDepth(%q) = %d, want %d", tc.rel, got, tc.want)
		}
	}
}

func TestDiscoverDepthFilteringAndSorting(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "root.mkv"))
	writeTestFile(t, filepath.Join(root, "UPPER.MKV"))
	writeTestFile(t, filepath.Join(root, "notes.txt"))
	writeTestFile(t, filepath.Join(root, ".tracktrim-temp.mkv"))
	writeTestFile(t, filepath.Join(root, "sub", "one.mkv"))
	writeTestFile(t, filepath.Join(root, "sub", "deep", "two.mkv"))
	writeTestFile(t, filepath.Join(root, "sub", "deep", "deeper", "three.mkv"))
	if err := os.Symlink(filepath.Join(root, "root.mkv"), filepath.Join(root, "link.mkv")); err != nil {
		t.Logf("symlink not created: %v", err)
	}

	cases := []struct {
		depth int
		want  []string
	}{
		{0, []string{"UPPER.MKV", "root.mkv"}},
		{1, []string{"UPPER.MKV", "root.mkv", "sub/one.mkv"}},
		{2, []string{"UPPER.MKV", "root.mkv", "sub/one.mkv", "sub/deep/two.mkv"}},
		{3, []string{"UPPER.MKV", "root.mkv", "sub/one.mkv", "sub/deep/two.mkv", "sub/deep/deeper/three.mkv"}},
	}
	for _, tc := range cases {
		sort.Strings(tc.want)
		cands, issues, err := discover(context.Background(), root, tc.depth)
		if err != nil {
			t.Fatalf("discover depth=%d: %v", tc.depth, err)
		}
		if len(issues) != 0 {
			t.Fatalf("discover depth=%d issues = %v", tc.depth, issues)
		}
		got := candidateRelPaths(cands)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("discover depth=%d = %v, want %v", tc.depth, got, tc.want)
		}
		for _, c := range cands {
			if !filepath.IsAbs(c.Path) {
				t.Errorf("candidate path %q is not absolute", c.Path)
			}
			if c.RelPath == "link.mkv" {
				t.Errorf("symlink candidate should be skipped")
			}
			if c.RelPath == ".tracktrim-temp.mkv" {
				t.Errorf("temporary candidate should be skipped")
			}
		}
	}
}

func TestDiscoverCanceled(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "one.mkv"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cands, issues, err := discover(ctx, root, 1)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("discover error = %v, want context.Canceled", err)
	}
	if len(cands) != 0 {
		t.Errorf("candidates = %v, want none", cands)
	}
	if len(issues) != 0 {
		t.Errorf("cancellation must not become ScanIssue, got %v", issues)
	}
}

func TestDiscoverMissingRoot(t *testing.T) {
	_, _, err := discover(context.Background(), filepath.Join(t.TempDir(), "missing"), 1)
	if err == nil {
		t.Fatal("discover on missing root returned nil error")
	}
}

func TestParseProbeJSON(t *testing.T) {
	data := []byte(`{
		"format": {"duration": "2.500000"},
		"streams": [
			{
				"index": 3,
				"codec_type": "subtitle",
				"codec_name": "subrip",
				"tags": {"title": "  Subs  "},
				"disposition": {"forced": 1, "default": 0, "none": 1}
			},
			{
				"index": 2,
				"codec_type": "audio",
				"codec_name": "aac",
				"profile": "LC",
				"channels": 2,
				"channel_layout": "stereo",
				"sample_rate": "48000",
				"tags": {"language": " RUS ", "title": " Russian "},
				"disposition": {"default": 1, "forced": 1}
			},
			{
				"index": 0,
				"codec_type": "video",
				"codec_name": "mpeg4",
				"channels": "not-a-number",
				"sample_rate": "",
				"disposition": {"none": 1}
			},
			{
				"index": 1,
				"codec_type": "audio",
				"tags": {"language": " ENG "},
				"disposition": {"comment": 1, "forced": 1, "default": 0}
			}
		]
	}`)

	res, err := parseProbeJSON(data)
	if err != nil {
		t.Fatalf("parseProbeJSON: %v", err)
	}
	if res.Duration != 2.5 {
		t.Errorf("duration = %v, want 2.5", res.Duration)
	}
	if len(res.Streams) != 4 {
		t.Fatalf("streams len = %d, want 4", len(res.Streams))
	}
	for i, wantIndex := range []int{0, 1, 2, 3} {
		if res.Streams[i].Index != wantIndex {
			t.Errorf("streams[%d].Index = %d, want %d", i, res.Streams[i].Index, wantIndex)
		}
	}

	video := res.Streams[0]
	if video.CodecName != "mpeg4" {
		t.Errorf("video codec = %q", video.CodecName)
	}
	if video.Channels != 0 || video.SampleRate != 0 {
		t.Errorf("video numeric normalization = channels %d rate %d, want 0/0", video.Channels, video.SampleRate)
	}
	if video.Language != "und" {
		t.Errorf("video language = %q, want und", video.Language)
	}
	if len(video.Dispositions) != 0 {
		t.Errorf("video dispositions = %v, want none", video.Dispositions)
	}

	audio1 := res.Streams[1]
	if audio1.CodecName != "unknown" {
		t.Errorf("audio1 codec = %q, want unknown", audio1.CodecName)
	}
	if audio1.Language != "eng" {
		t.Errorf("audio1 language = %q, want eng", audio1.Language)
	}
	if !reflect.DeepEqual(audio1.Dispositions, []string{"comment", "forced"}) {
		t.Errorf("audio1 dispositions = %v, want [comment forced]", audio1.Dispositions)
	}

	audio2 := res.Streams[2]
	if audio2.Language != "rus" || audio2.Title != "Russian" {
		t.Errorf("audio2 lang/title = %q/%q", audio2.Language, audio2.Title)
	}
	if audio2.Profile != "LC" || audio2.Channels != 2 || audio2.ChannelLayout != "stereo" || audio2.SampleRate != 48000 {
		t.Errorf("audio2 fields = %+v", audio2)
	}
	if !reflect.DeepEqual(audio2.Dispositions, []string{"default", "forced"}) {
		t.Errorf("audio2 dispositions = %v", audio2.Dispositions)
	}

	sub := res.Streams[3]
	if sub.Title != "Subs" || sub.Language != "und" {
		t.Errorf("sub title/lang = %q/%q", sub.Title, sub.Language)
	}
	if !reflect.DeepEqual(sub.Dispositions, []string{"forced"}) {
		t.Errorf("sub dispositions = %v", sub.Dispositions)
	}

	if len(res.Audio) != 2 || res.Audio[0].Index != 1 || res.Audio[1].Index != 2 {
		t.Errorf("audio subset = %+v", res.Audio)
	}
	if len(res.Subtitles) != 1 || res.Subtitles[0].Index != 3 {
		t.Errorf("subtitles subset = %+v", res.Subtitles)
	}
}

func TestParseProbeJSONMissingStreams(t *testing.T) {
	if _, err := parseProbeJSON([]byte(`{"format":{"duration":"1.0"}}`)); err == nil {
		t.Fatal("expected error for missing streams field")
	}
	res, err := parseProbeJSON([]byte(`{"format":{"duration":"N/A"},"streams":[]}`))
	if err != nil {
		t.Fatalf("empty streams should be valid: %v", err)
	}
	if len(res.Streams) != 0 || res.Duration != 0 {
		t.Errorf("empty streams result = %+v", res)
	}
}
