package cli

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"tracktrim/internal/group"
)

var (
	titleStyle     = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6"))
	audioStyle     = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6"))
	subtitleStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("5"))
	selectedStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	cursorStyle    = lipgloss.NewStyle().Reverse(true)
	dimStyle       = lipgloss.NewStyle().Faint(true)
	successStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	errorStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	warningStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	radioOnStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	radioOffStyle  = lipgloss.NewStyle().Faint(true)
	barFilledStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	barEmptyStyle  = lipgloss.NewStyle().Faint(true)
)

var modeLabels = [3]string{
	"Copy changed files to another directory",
	"Back up originals as <file>.bak and replace",
	"Replace originals",
}

const (
	labelFiles       = "Files to process"
	labelUnchanged   = "Unchanged"
	labelRemoveAudio = "Audio tracks to remove"
	labelRemoveSubs  = "Subtitles to remove"
	labelMode        = "Mode"
	labelOutputDir   = "Output directory"

	noMediaMsg     = "No media files found"
	nothingToDoMsg = "No tracks selected for removal. Nothing to do."
)

func allAudioWarning(n int) string {
	return fmt.Sprintf("Warning: %d file(s) will lose all audio tracks.", n)
}

func groupFileSummary(g group.Group) string {
	summary := fmt.Sprintf("%d files", len(g.Files))
	if len(g.Files) == 0 {
		return summary
	}
	limit := len(g.Files)
	if limit > 3 {
		limit = 3
	}
	examples := make([]string, 0, limit)
	for _, f := range g.Files[:limit] {
		examples = append(examples, f.RelPath)
	}
	summary += ": " + strings.Join(examples, ", ")
	if len(g.Files) > 3 {
		summary += fmt.Sprintf(" ... +%d more", len(g.Files)-3)
	}
	return summary
}

func formatGroupHeading(g group.Group) string {
	return g.ID + " — " + groupFileSummary(g)
}
