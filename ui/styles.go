package ui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// Version is printed by --version and shown in the topbar. It is a var so
// release builds can stamp it via -ldflags "-X clouds/ui.Version=...".
var Version = "0.1.0"

// VersionLabel returns the version with exactly one leading v.
func VersionLabel() string { return "v" + strings.TrimLeft(Version, "v") }

// Commit and Date are stamped by release builds ("-X clouds/ui.Commit=...");
// empty in dev builds, in which case --version omits them.
var (
	Commit string
	Date   string
)

const (
	accentAWS      = "#ff9900"
	accentGCP      = "#4285f4"
	accentAzure    = "#0078d4"
	accentFallback = "#8be9fd"
)

func accentFor(providerID string) lipgloss.Color {
	switch providerID {
	case "aws":
		return lipgloss.Color(accentAWS)
	case "gcp":
		return lipgloss.Color(accentGCP)
	case "azure":
		return lipgloss.Color(accentAzure)
	default:
		return lipgloss.Color(accentFallback)
	}
}

// accentRule renders the horizontal separator below the topbar in the
// provider's accent colour.
func accentRule(accent lipgloss.Color, width int) string {
	return lipgloss.NewStyle().Foreground(accent).Render(strings.Repeat("─", width))
}

var (
	dimStyle    = lipgloss.NewStyle().Faint(true)
	errStyle    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("196"))
	okStyle     = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("82"))
	filterStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("220"))
	sortStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("81"))

	// Log severity tags in the follow view (softer than errStyle so whole
	// lines don't shout).
	logErrorStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	logWarnStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
)
