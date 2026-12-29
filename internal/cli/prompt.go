package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
)

var errCancelled = errors.New("cancelled")

type prompter struct {
	in  *bufio.Reader
	out io.Writer
}

func newPrompter(in io.Reader, out io.Writer) *prompter {
	return &prompter{in: bufio.NewReader(in), out: out}
}

func (p *prompter) readLine(ctx context.Context, prompt string) (string, error) {
	fmt.Fprint(p.out, prompt)
	type readResult struct {
		line string
		err  error
	}
	ch := make(chan readResult, 1)
	go func() {
		line, err := p.in.ReadString('\n')
		ch <- readResult{line: line, err: err}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case res := <-ch:
		if res.err != nil {
			if errors.Is(res.err, io.EOF) {
				if res.line == "" {
					return "", errCancelled
				}
				return strings.TrimSpace(res.line), nil
			}
			return "", res.err
		}
		return strings.TrimSpace(res.line), nil
	}
}

func parseKeep(input string, n int) ([]bool, error) {
	trimmed := strings.TrimSpace(input)
	keep := make([]bool, n)
	if trimmed == "" || strings.EqualFold(trimmed, "all") {
		for i := range keep {
			keep[i] = true
		}
		return keep, nil
	}
	if strings.EqualFold(trimmed, "none") {
		return keep, nil
	}
	tokens := strings.FieldsFunc(trimmed, func(r rune) bool {
		return r == ',' || unicode.IsSpace(r)
	})
	if len(tokens) == 0 {
		return nil, fmt.Errorf("no track numbers given; use 'all', 'none', or numbers 1-%d", n)
	}
	for _, tok := range tokens {
		num, err := strconv.Atoi(tok)
		if err != nil {
			return nil, fmt.Errorf("invalid track number %q; use 'all', 'none', or numbers 1-%d", tok, n)
		}
		if num < 1 || num > n {
			return nil, fmt.Errorf("track number %d out of range 1-%d", num, n)
		}
		keep[num-1] = true
	}
	return keep, nil
}

func expandHome(path string) (string, error) {
	if path != "~" && !strings.HasPrefix(path, "~/") && !strings.HasPrefix(path, `~\`) {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if path == "~" {
		return home, nil
	}
	return filepath.Join(home, path[2:]), nil
}
