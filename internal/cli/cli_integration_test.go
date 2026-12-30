//go:build integration

package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"tracktrim/internal/group"
	"tracktrim/internal/media"
	"tracktrim/internal/remux"
)

type mediaTools struct {
	ffmpeg  string
	ffprobe string
}

func requireMediaTools(t *testing.T) mediaTools {
	t.Helper()
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Fatalf("ffmpeg not found in PATH: %v", err)
	}
	ffprobePath, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Fatalf("ffprobe not found in PATH: %v", err)
	}
	return mediaTools{ffmpeg: ffmpegPath, ffprobe: ffprobePath}
}

func runFFmpeg(t *testing.T, ffmpegPath string, args ...string) {
	t.Helper()
	cmd := exec.Command(ffmpegPath, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ffmpeg %v failed: %v\n%s", args, err, out)
	}
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("read %s: %v", src, err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(dst), err)
	}
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		t.Fatalf("write %s: %v", dst, err)
	}
}

func createBaseFixture(t *testing.T, ffmpegPath string) string {
	t.Helper()
	base := filepath.Join(t.TempDir(), "media")
	for _, dir := range []string{
		base,
		filepath.Join(base, "sub"),
		filepath.Join(base, "deep", "deeper"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}

	srtDir := t.TempDir()
	engSRT := filepath.Join(srtDir, "eng.srt")
	rusSRT := filepath.Join(srtDir, "rus.srt")
	if err := os.WriteFile(engSRT, []byte("1\n00:00:00,000 --> 00:00:01,000\neng\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rusSRT, []byte("1\n00:00:00,000 --> 00:00:01,000\nrus\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	one := filepath.Join(base, "one.mkv")
	runFFmpeg(t, ffmpegPath,
		"-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=size=160x90:rate=10",
		"-f", "lavfi", "-i", "sine=frequency=440",
		"-f", "lavfi", "-i", "sine=frequency=660",
		"-f", "lavfi", "-i", "sine=frequency=880",
		"-i", engSRT, "-i", rusSRT,
		"-map", "0:v", "-map", "1:a", "-map", "2:a", "-map", "3:a", "-map", "4:s", "-map", "5:s",
		"-t", "2",
		"-c:v", "mpeg4", "-c:a", "aac", "-c:s", "subrip",
		"-metadata:s:a:0", "language=eng",
		"-metadata:s:a:1", "language=eng",
		"-metadata:s:a:2", "language=rus",
		"-metadata:s:a:0", "title=Main",
		"-metadata:s:a:1", "title=Commentary",
		"-metadata:s:a:2", "title=Russian",
		"-metadata:s:s:0", "language=eng",
		"-metadata:s:s:1", "language=rus",
		"-disposition:a:0", "default",
		"-disposition:a:1", "0",
		"-disposition:a:2", "0",
		"-disposition:s:0", "0",
		"-disposition:s:1", "forced",
		one,
	)

	copyFile(t, one, filepath.Join(base, "sub", "two.mkv"))
	copyFile(t, one, filepath.Join(base, "deep", "deeper", "three.mkv"))

	runFFmpeg(t, ffmpegPath,
		"-hide_banner", "-loglevel", "error",
		"-i", one,
		"-map", "0:v", "-map", "0:a:0",
		"-c", "copy",
		filepath.Join(base, "single.mkv"),
	)
	return base
}

func cloneFixture(t *testing.T, base string) string {
	t.Helper()
	dst := filepath.Join(t.TempDir(), "media")
	err := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(base, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, info.Mode().Perm())
	})
	if err != nil {
		t.Fatalf("clone fixture: %v", err)
	}
	return dst
}

func runCLIForIntegration(t *testing.T, root, input string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{root}, strings.NewReader(input), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func probeForTest(t *testing.T, ffprobePath, path string) media.ProbeResult {
	t.Helper()
	res, err := media.ProbeStreams(context.Background(), ffprobePath, path)
	if err != nil {
		t.Fatalf("probe %s: %v", path, err)
	}
	return res
}

func hasDisposition(s media.Stream, name string) bool {
	for _, d := range s.Dispositions {
		if d == name {
			return true
		}
	}
	return false
}

func assertRemuxedOutput(t *testing.T, ffprobePath, path string) {
	t.Helper()
	res := probeForTest(t, ffprobePath, path)
	if len(res.Streams) != 4 {
		t.Fatalf("%s: got %d streams, want 4: %+v", path, len(res.Streams), res.Streams)
	}
	video, audio, subtitles := 0, 0, 0
	for _, s := range res.Streams {
		switch s.CodecType {
		case "video":
			video++
		case "audio":
			audio++
		case "subtitle":
			subtitles++
		}
	}
	if video != 1 || audio != 2 || subtitles != 1 {
		t.Fatalf("%s: stream types video=%d audio=%d subtitles=%d, want 1/2/1",
			path, video, audio, subtitles)
	}
	if len(res.Audio) != 2 {
		t.Fatalf("%s: len(Audio) = %d, want 2", path, len(res.Audio))
	}
	a0, a1 := res.Audio[0], res.Audio[1]
	if a0.CodecName != "aac" || a1.CodecName != "aac" {
		t.Errorf("%s: audio codecs = %q, %q, want aac", path, a0.CodecName, a1.CodecName)
	}
	if a0.Language != "eng" || a0.Title != "Commentary" {
		t.Errorf("%s: audio[0] lang/title = %q/%q, want eng/Commentary", path, a0.Language, a0.Title)
	}
	if a1.Language != "rus" || a1.Title != "Russian" {
		t.Errorf("%s: audio[1] lang/title = %q/%q, want rus/Russian", path, a1.Language, a1.Title)
	}
	for i, s := range res.Audio {
		if hasDisposition(s, "default") {
			t.Errorf("%s: audio[%d] unexpectedly has default disposition", path, i)
		}
		if hasDisposition(s, "forced") {
			t.Errorf("%s: audio[%d] unexpectedly has forced disposition", path, i)
		}
	}
	if len(res.Subtitles) != 1 {
		t.Fatalf("%s: len(Subtitles) = %d, want 1", path, len(res.Subtitles))
	}
	sub := res.Subtitles[0]
	if sub.CodecName != "subrip" {
		t.Errorf("%s: subtitle codec = %q, want subrip", path, sub.CodecName)
	}
	if sub.Language != "rus" {
		t.Errorf("%s: subtitle language = %q, want rus", path, sub.Language)
	}
	if hasDisposition(sub, "default") {
		t.Errorf("%s: subtitle unexpectedly has default disposition", path)
	}
	if !hasDisposition(sub, "forced") {
		t.Errorf("%s: subtitle missing forced disposition: %v", path, sub.Dispositions)
	}
}

func listRelFiles(t *testing.T, root string) []string {
	t.Helper()
	var rels []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rels = append(rels, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	sort.Strings(rels)
	return rels
}

func assertNoTempFiles(t *testing.T, root string) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.HasPrefix(d.Name(), ".tracktrim-") {
			t.Errorf("temporary file left behind: %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
}

func readFileForTest(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}

func TestCLIIntegrationCopy(t *testing.T) {
	tools := requireMediaTools(t)
	base := createBaseFixture(t, tools.ffmpeg)
	root := cloneFixture(t, base)
	outDir := filepath.Join(t.TempDir(), "out")

	origOne := readFileForTest(t, filepath.Join(root, "one.mkv"))
	origTwo := readFileForTest(t, filepath.Join(root, "sub", "two.mkv"))
	origSingle := readFileForTest(t, filepath.Join(root, "single.mkv"))

	input := fmt.Sprintf("2,3\n2\n\n1\n%s\ny\n", outDir)
	code, stdout, stderr := runCLIForIntegration(t, root, input)
	if code != 0 {
		t.Fatalf("code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	for _, want := range []string{
		"Group 1 — 2 files",
		"Group 2 — 1 files",
		"one.mkv",
		"single.mkv",
		"Processing 1/2 one.mkv",
		"Done 1/2 one.mkv",
		"Processing 2/2 sub/two.mkv",
		"Done 2/2 sub/two.mkv",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout missing %q\nstdout:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "three.mkv") {
		t.Errorf("three.mkv should not be discovered at default depth 1:\n%s", stdout)
	}

	gotFiles := listRelFiles(t, outDir)
	wantFiles := []string{"one.mkv", "sub/two.mkv"}
	if !reflect.DeepEqual(gotFiles, wantFiles) {
		t.Fatalf("output files = %v, want %v", gotFiles, wantFiles)
	}
	assertRemuxedOutput(t, tools.ffprobe, filepath.Join(outDir, "one.mkv"))
	assertRemuxedOutput(t, tools.ffprobe, filepath.Join(outDir, "sub", "two.mkv"))

	if after := readFileForTest(t, filepath.Join(root, "one.mkv")); !bytes.Equal(origOne, after) {
		t.Error("source one.mkv changed during copy")
	}
	if after := readFileForTest(t, filepath.Join(root, "sub", "two.mkv")); !bytes.Equal(origTwo, after) {
		t.Error("source sub/two.mkv changed during copy")
	}
	if after := readFileForTest(t, filepath.Join(root, "single.mkv")); !bytes.Equal(origSingle, after) {
		t.Error("single.mkv changed during copy")
	}
	srcProbe := probeForTest(t, tools.ffprobe, filepath.Join(root, "one.mkv"))
	if len(srcProbe.Streams) != 6 {
		t.Errorf("source one.mkv has %d streams, want 6", len(srcProbe.Streams))
	}
	assertNoTempFiles(t, root)
	assertNoTempFiles(t, outDir)

	// Overwrite protection: repeating the copy must fail without altering output.
	outOneBefore := readFileForTest(t, filepath.Join(outDir, "one.mkv"))
	outTwoBefore := readFileForTest(t, filepath.Join(outDir, "sub", "two.mkv"))
	code, stdout, stderr = runCLIForIntegration(t, root, input)
	if code != 1 {
		t.Fatalf("repeat copy code = %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "one.mkv: destination exists:") {
		t.Errorf("stderr missing destination exists for one.mkv: %q", stderr)
	}
	if !strings.Contains(stderr, "sub/two.mkv: destination exists:") {
		t.Errorf("stderr missing destination exists for sub/two.mkv: %q", stderr)
	}
	if strings.Count(stderr, "destination exists") != 2 {
		t.Errorf("stderr should report both destination conflicts: %q", stderr)
	}
	if after := readFileForTest(t, filepath.Join(outDir, "one.mkv")); !bytes.Equal(outOneBefore, after) {
		t.Error("existing output one.mkv changed on overwrite attempt")
	}
	if after := readFileForTest(t, filepath.Join(outDir, "sub", "two.mkv")); !bytes.Equal(outTwoBefore, after) {
		t.Error("existing output sub/two.mkv changed on overwrite attempt")
	}
	assertNoTempFiles(t, outDir)
}

func TestCLIIntegrationBackup(t *testing.T) {
	tools := requireMediaTools(t)
	base := createBaseFixture(t, tools.ffmpeg)
	root := cloneFixture(t, base)

	origOne := readFileForTest(t, filepath.Join(root, "one.mkv"))
	origTwo := readFileForTest(t, filepath.Join(root, "sub", "two.mkv"))
	origSingle := readFileForTest(t, filepath.Join(root, "single.mkv"))

	code, stdout, stderr := runCLIForIntegration(t, root, "2,3\n2\n\n2\ny\n")
	if code != 0 {
		t.Fatalf("code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}

	bakOne := readFileForTest(t, filepath.Join(root, "one.mkv.bak"))
	if !bytes.Equal(bakOne, origOne) {
		t.Error("one.mkv.bak does not match original bytes")
	}
	bakTwo := readFileForTest(t, filepath.Join(root, "sub", "two.mkv.bak"))
	if !bytes.Equal(bakTwo, origTwo) {
		t.Error("sub/two.mkv.bak does not match original bytes")
	}
	if _, err := os.Stat(filepath.Join(root, "single.mkv.bak")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("single.mkv.bak should not exist (stat err = %v)", err)
	}
	assertRemuxedOutput(t, tools.ffprobe, filepath.Join(root, "one.mkv"))
	assertRemuxedOutput(t, tools.ffprobe, filepath.Join(root, "sub", "two.mkv"))
	if after := readFileForTest(t, filepath.Join(root, "single.mkv")); !bytes.Equal(origSingle, after) {
		t.Error("single.mkv changed during backup mode")
	}
	assertNoTempFiles(t, root)
}

func TestCLIIntegrationReplace(t *testing.T) {
	tools := requireMediaTools(t)
	base := createBaseFixture(t, tools.ffmpeg)
	root := cloneFixture(t, base)

	origSingle := readFileForTest(t, filepath.Join(root, "single.mkv"))

	code, stdout, stderr := runCLIForIntegration(t, root, "2,3\n2\n\n3\ny\n")
	if code != 0 {
		t.Fatalf("code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	assertRemuxedOutput(t, tools.ffprobe, filepath.Join(root, "one.mkv"))
	assertRemuxedOutput(t, tools.ffprobe, filepath.Join(root, "sub", "two.mkv"))
	if after := readFileForTest(t, filepath.Join(root, "single.mkv")); !bytes.Equal(origSingle, after) {
		t.Error("single.mkv changed during replace mode")
	}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".bak") {
			t.Errorf("unexpected backup file after replace: %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	assertNoTempFiles(t, root)
}

func TestRemuxExecuteFailureAndCancelCleanup(t *testing.T) {
	tools := requireMediaTools(t)
	base := createBaseFixture(t, tools.ffmpeg)
	root := cloneFixture(t, base)
	one := filepath.Join(root, "one.mkv")
	original := readFileForTest(t, one)

	info, err := os.Stat(one)
	if err != nil {
		t.Fatal(err)
	}
	probeRes := probeForTest(t, tools.ffprobe, one)
	runner := remux.Runner{FFmpegPath: tools.ffmpeg, FFprobePath: tools.ffprobe}

	badJob := group.Job{
		Source:      one,
		RelPath:     "one.mkv",
		Size:        info.Size(),
		Duration:    probeRes.Duration,
		MtimeNS:     info.ModTime().UnixNano(),
		FileMode:    info.Mode().Perm(),
		KeptStreams: []media.Stream{{Index: 999, CodecType: "video", CodecName: "mpeg4"}},
	}
	if err := runner.Execute(context.Background(), badJob, remux.ModeReplace, "", nil); err == nil {
		t.Fatal("expected error from ffmpeg for nonexistent stream index")
	}
	if after := readFileForTest(t, one); !bytes.Equal(original, after) {
		t.Error("source changed after failed remux")
	}
	assertNoTempFiles(t, root)

	validJob := group.Job{
		Source:      one,
		RelPath:     "one.mkv",
		Size:        info.Size(),
		Duration:    probeRes.Duration,
		MtimeNS:     info.ModTime().UnixNano(),
		FileMode:    info.Mode().Perm(),
		KeptStreams: append([]media.Stream(nil), probeRes.Streams...),
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = runner.Execute(ctx, validJob, remux.ModeReplace, "", nil)
	if err == nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Execute error = %v, want context.Canceled", err)
	}
	if after := readFileForTest(t, one); !bytes.Equal(original, after) {
		t.Error("source changed after canceled remux")
	}
	assertNoTempFiles(t, root)
}
