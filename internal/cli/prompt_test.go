package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestParseKeep(t *testing.T) {
	allThree := []bool{true, true, true}
	noneThree := []bool{false, false, false}
	cases := []struct {
		name    string
		input   string
		n       int
		want    []bool
		wantErr bool
	}{
		{"empty", "", 3, allThree, false},
		{"all", "all", 3, allThree, false},
		{"all uppercase", "ALL", 3, allThree, false},
		{"all spaced", "  All  ", 3, allThree, false},
		{"none", "none", 3, noneThree, false},
		{"none mixed case", "NoNe", 3, noneThree, false},
		{"comma numbers", "2,3", 3, []bool{false, true, true}, false},
		{"space numbers", "2 3", 3, []bool{false, true, true}, false},
		{"duplicates", "1, 1, 2", 3, []bool{true, true, false}, false},
		{"empty token between", "2,,3", 3, []bool{false, true, true}, false},
		{"only spaces", "   ", 3, allThree, false},
		{"zero", "0", 3, nil, true},
		{"negative", "-1", 3, nil, true},
		{"above n", "4", 3, nil, true},
		{"letters", "abc", 3, nil, true},
		{"mixed letters", "1,abc", 3, nil, true},
		{"only comma", ",", 3, nil, true},
		{"only comma separators", " , ", 3, nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseKeep(tc.input, tc.n)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parseKeep(%q, %d) = %v, want error", tc.input, tc.n, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseKeep(%q, %d): %v", tc.input, tc.n, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("parseKeep(%q, %d) = %v, want %v", tc.input, tc.n, got, tc.want)
			}
		})
	}
}

func TestExpandHome(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("UserHomeDir: %v", err)
	}
	cases := []struct {
		in   string
		want string
	}{
		{"~", home},
		{"~/media", filepath.Join(home, "media")},
		{`~\media`, filepath.Join(home, "media")},
		{"relative/path", "relative/path"},
		{"/absolute/path", "/absolute/path"},
		{"~other", "~other"},
	}
	for _, tc := range cases {
		got, err := expandHome(tc.in)
		if err != nil {
			t.Errorf("expandHome(%q): %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("expandHome(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
