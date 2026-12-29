package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runForTest(ctx context.Context, args []string, stdin string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = Run(ctx, args, strings.NewReader(stdin), &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestHelpGoesToStdout(t *testing.T) {
	code, stdout, stderr := runForTest(context.Background(), []string{"--help"}, "")
	if code != 0 {
		t.Fatalf("code = %d, want 0; stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "Usage:") || !strings.Contains(stdout, "tracktrim") {
		t.Errorf("stdout missing usage: %q", stdout)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
}

func TestArgumentErrors(t *testing.T) {
	root := t.TempDir()
	filePath := filepath.Join(t.TempDir(), "not-a-dir.txt")
	if err := os.WriteFile(filePath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "missing")

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"unknown flag", []string{"--definitely-unknown"}, "flag provided but not defined"},
		{"extra positional", []string{root, "extra"}, "unexpected positional argument"},
		{"flags after path", []string{root, "--depth", "0"}, "unexpected positional argument"},
		{"negative depth", []string{"--depth=-1", root}, "depth must be >= 0"},
		{"non-numeric depth", []string{"--depth=abc", root}, "invalid value"},
		{"not a directory", []string{filePath}, "not a directory"},
		{"missing path", []string{missing}, "invalid path"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runForTest(context.Background(), tc.args, "")
			if code != 2 {
				t.Errorf("code = %d, want 2; stderr=%q", code, stderr)
			}
			if !strings.Contains(stderr, tc.want) {
				t.Errorf("stderr = %q, want substring %q", stderr, tc.want)
			}
			if !strings.Contains(stderr, "Usage:") {
				t.Errorf("stderr missing usage: %q", stderr)
			}
			if stdout != "" {
				t.Errorf("stdout = %q, want empty", stdout)
			}
		})
	}
}

func TestMissingFFmpegReturns127(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	root := t.TempDir()
	code, stdout, stderr := runForTest(context.Background(), []string{root}, "")
	if code != 127 {
		t.Fatalf("code = %d, want 127; stderr=%q", code, stderr)
	}
	if !strings.Contains(stderr, "ffmpeg") {
		t.Errorf("stderr = %q, want mention of ffmpeg", stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
}

func TestCanceledContextReturns130BeforeLookup(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	code, stdout, stderr := runForTest(ctx, []string{root}, "")
	if code != 130 {
		t.Fatalf("code = %d, want 130; stderr=%q", code, stderr)
	}
	if stdout != "" || stderr != "" {
		t.Errorf("output on canceled context: stdout=%q stderr=%q", stdout, stderr)
	}
}
