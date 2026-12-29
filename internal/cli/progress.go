package cli

import (
	"fmt"
	"io"
	"os"

	"tracktrim/internal/group"
	"tracktrim/internal/remux"
)

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

func clampProgress(f float64) float64 {
	if f < 0 {
		return 0
	}
	if f > 1 {
		return 1
	}
	return f
}

func renderProgress(
	w io.Writer,
	fileIndex, fileCount int,
	completedBytes, totalBytes int64,
	job group.Job,
	p remux.Progress,
) {
	overall := 100.0
	if totalBytes > 0 {
		cur := float64(completedBytes)
		if p.Known {
			cur += clampProgress(p.Fraction) * float64(job.Size)
		}
		overall = cur / float64(totalBytes) * 100
	}
	if overall < 0 {
		overall = 0
	} else if overall > 100 {
		overall = 100
	}
	fileFraction := "?"
	if p.Known {
		fileFraction = fmt.Sprintf("%.0f%%", clampProgress(p.Fraction)*100)
	}
	fmt.Fprintf(w, "\r[file %d/%d] %.0f%% overall | %s %s",
		fileIndex, fileCount, overall, job.RelPath, fileFraction)
}
