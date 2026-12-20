package tui

import (
	"strings"

	"github.com/charmbracelet/glamour"
)

// RenderMarkdown formats Markdown for terminal display using an explicit Glamour style
// ("dark", "light", or "ascii") to avoid blocking OSC terminal queries on Windows pipes.
func RenderMarkdown(md string, width int, styleName string) string {
	trimmed := strings.TrimSpace(md)
	if trimmed == "" {
		return ""
	}
	wrap := width - 4
	if wrap < 20 {
		wrap = 20
	}
	if styleName == "" {
		styleName = "dark"
	}
	renderer, err := glamour.NewTermRenderer(
		glamour.WithStandardStyle(styleName),
		glamour.WithWordWrap(wrap),
	)
	if err != nil {
		return trimmed
	}
	rendered, err := renderer.Render(trimmed)
	if err != nil {
		return trimmed
	}
	out := strings.TrimSpace(rendered)
	if styleName == "ascii" {
		out = sanitizeASCII(out)
	}
	return out
}

func sanitizeASCII(s string) string {
	replacer := strings.NewReplacer(
		"•", "*",
		"◦", "-",
		"▪", "*",
		"─", "-",
		"━", "-",
		"│", "|",
		"┃", "|",
		"…", "...",
		"“", "\"",
		"”", "\"",
		"‘", "'",
		"’", "'",
	)
	return replacer.Replace(s)
}
