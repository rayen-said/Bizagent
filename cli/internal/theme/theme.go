package theme

import "github.com/charmbracelet/lipgloss"

// Palette holds light/dark adaptive terminal colors.
type Palette struct {
	Brand     lipgloss.AdaptiveColor
	Muted     lipgloss.AdaptiveColor
	User      lipgloss.AdaptiveColor
	Assistant lipgloss.AdaptiveColor
	ToolRun   lipgloss.AdaptiveColor
	ToolOK    lipgloss.AdaptiveColor
	Warning   lipgloss.AdaptiveColor
	Error     lipgloss.AdaptiveColor
	Border    lipgloss.AdaptiveColor
	StatusBg  lipgloss.AdaptiveColor
	StatusFg  lipgloss.AdaptiveColor
}

// Icons holds terminal glyphs with pure 7-bit ASCII fallback when --no-icons is set.
type Icons struct {
	Bullet    string
	Prompt    string
	Success   string
	Error     string
	Running   string
	Warning   string
	Assistant string
}

// Theme bundles adaptive colors, icons, borders, and Lip Gloss styles.
type Theme struct {
	NoIcons         bool
	Colors          Palette
	Icons           Icons
	Border          lipgloss.Border
	Banner          lipgloss.Style
	ChatBox         lipgloss.Style
	InputBox        lipgloss.Style
	UserHeader      lipgloss.Style
	AssistantHeader lipgloss.Style
	ToolBadge       lipgloss.Style
	WarningText     lipgloss.Style
	ErrorText       lipgloss.Style
	StatusBar       lipgloss.Style
}

// DefaultPalette returns light/dark terminal adaptive color pairs.
func DefaultPalette() Palette {
	return Palette{
		Brand:     lipgloss.AdaptiveColor{Light: "#1D4ED8", Dark: "#60A5FA"},
		Muted:     lipgloss.AdaptiveColor{Light: "#6B7280", Dark: "#9CA3AF"},
		User:      lipgloss.AdaptiveColor{Light: "#0F766E", Dark: "#2DD4BF"},
		Assistant: lipgloss.AdaptiveColor{Light: "#4338CA", Dark: "#A5B4FC"},
		ToolRun:   lipgloss.AdaptiveColor{Light: "#B45309", Dark: "#FBBF24"},
		ToolOK:    lipgloss.AdaptiveColor{Light: "#15803D", Dark: "#4ADE80"},
		Warning:   lipgloss.AdaptiveColor{Light: "#C2410C", Dark: "#FB923C"},
		Error:     lipgloss.AdaptiveColor{Light: "#B91C1C", Dark: "#F87171"},
		Border:    lipgloss.AdaptiveColor{Light: "#D1D5DB", Dark: "#4B5563"},
		StatusBg:  lipgloss.AdaptiveColor{Light: "#E5E7EB", Dark: "#1F2937"},
		StatusFg:  lipgloss.AdaptiveColor{Light: "#111827", Dark: "#F9FAFB"},
	}
}

// IconsForMode returns Unicode glyphs by default or strict 7-bit ASCII when noIcons is true.
func IconsForMode(noIcons bool) Icons {
	if noIcons {
		return Icons{
			Bullet:    "*",
			Prompt:    ">",
			Success:   "[OK]",
			Error:     "[ERR]",
			Running:   "[...]",
			Warning:   "[!]",
			Assistant: "#",
		}
	}
	return Icons{
		Bullet:    "●",
		Prompt:    "❯",
		Success:   "✓",
		Error:     "✗",
		Running:   "⟳",
		Warning:   "⚠",
		Assistant: "◆",
	}
}

// GlamourStyle picks an explicit Glamour theme without triggering blocking OSC queries.
func GlamourStyle(noIcons, darkBackground bool) string {
	if noIcons {
		return "ascii"
	}
	if darkBackground {
		return "dark"
	}
	return "light"
}

// New constructs a Theme configured for Unicode or --no-icons ASCII mode.
func New(noIcons bool) Theme {
	colors := DefaultPalette()
	icons := IconsForMode(noIcons)
	border := lipgloss.RoundedBorder()
	if noIcons {
		border = lipgloss.ASCIIBorder()
	}

	return Theme{
		NoIcons: noIcons,
		Colors:  colors,
		Icons:   icons,
		Border:  border,
		Banner: lipgloss.NewStyle().
			Bold(true).
			Foreground(colors.Brand),
		ChatBox: lipgloss.NewStyle().
			Border(border).
			BorderForeground(colors.Border),
		InputBox: lipgloss.NewStyle().
			Border(border).
			BorderForeground(colors.Brand),
		UserHeader: lipgloss.NewStyle().
			Bold(true).
			Foreground(colors.User),
		AssistantHeader: lipgloss.NewStyle().
			Bold(true).
			Foreground(colors.Assistant),
		ToolBadge: lipgloss.NewStyle().
			Foreground(colors.ToolOK),
		WarningText: lipgloss.NewStyle().
			Bold(true).
			Foreground(colors.Warning),
		ErrorText: lipgloss.NewStyle().
			Bold(true).
			Foreground(colors.Error),
		StatusBar: lipgloss.NewStyle().
			Foreground(colors.StatusFg).
			Background(colors.StatusBg).
			Padding(0, 1),
	}
}
