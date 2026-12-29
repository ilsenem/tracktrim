package remux

import (
	"reflect"
	"strings"
	"testing"

	"tracktrim/internal/group"
	"tracktrim/internal/media"
)

func TestFFmpegArgs(t *testing.T) {
	job := group.Job{
		Source: "/media/one.mkv",
		KeptStreams: []media.Stream{
			{Index: 0, CodecType: "video", CodecName: "mpeg4"},
			{Index: 2, CodecType: "audio", CodecName: "aac", Dispositions: []string{"default", "forced"}},
			{Index: 5, CodecType: "subtitle", CodecName: "subrip", Dispositions: []string{"forced"}},
			{Index: 8, CodecType: "attachment", CodecName: "ttf"},
		},
	}
	tempPath := "/tmp/.tracktrim-123456.mkv"
	got := FFmpegArgs(job, tempPath)
	want := []string{
		"-hide_banner",
		"-loglevel", "error",
		"-nostdin",
		"-progress", "pipe:1",
		"-i", "/media/one.mkv",
		"-map", "0:0",
		"-map", "0:2",
		"-map", "0:5",
		"-map", "0:8",
		"-map_metadata", "0",
		"-map_chapters", "0",
		"-c", "copy",
		"-disposition:0", "0",
		"-disposition:1", "default+forced",
		"-disposition:2", "forced",
		"-disposition:3", "0",
		"-y", tempPath,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("FFmpegArgs mismatch:\n got: %v\nwant: %v", got, want)
	}

	copyCount := 0
	for i, arg := range got {
		if arg == "-c" {
			copyCount++
			if i+1 >= len(got) || got[i+1] != "copy" {
				t.Errorf("-c at %d is not followed by copy", i)
			}
		}
		if strings.HasPrefix(arg, "-c:") || strings.HasPrefix(arg, "-filter") ||
			arg == "-vf" || arg == "-af" || arg == "-c:v" || arg == "-c:a" || arg == "-c:s" {
			t.Errorf("unexpected transcoding/filter argument %q", arg)
		}
	}
	if copyCount != 1 {
		t.Errorf("found %d -c arguments, want exactly 1 stream copy", copyCount)
	}
}

func TestFFmpegArgsDoesNotAddDefaultDisposition(t *testing.T) {
	job := group.Job{
		Source: "/media/one.mkv",
		KeptStreams: []media.Stream{
			{Index: 0, CodecType: "video", CodecName: "mpeg4"},
			{Index: 2, CodecType: "audio", CodecName: "aac"},
			{Index: 3, CodecType: "audio", CodecName: "aac"},
			{Index: 4, CodecType: "subtitle", CodecName: "subrip"},
		},
	}
	args := FFmpegArgs(job, "/tmp/.tracktrim-x.mkv")
	var dispositions []string
	for i := range args {
		if strings.HasPrefix(args[i], "-disposition:") {
			if i+1 >= len(args) {
				t.Fatalf("%s missing value", args[i])
			}
			dispositions = append(dispositions, args[i]+"="+args[i+1])
		}
	}
	want := []string{
		"-disposition:0=0",
		"-disposition:1=0",
		"-disposition:2=0",
		"-disposition:3=0",
	}
	if !reflect.DeepEqual(dispositions, want) {
		t.Errorf("dispositions = %v, want %v", dispositions, want)
	}
	for _, arg := range args {
		if strings.Contains(arg, "default") {
			t.Errorf("unexpected default disposition in args: %q", arg)
		}
	}
}
