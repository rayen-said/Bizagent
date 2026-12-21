package tui

import (
	"fmt"
	"strings"
)

const BannerCollapseWidth = 80

const asciiLogo = "" +
	"  _     _                                 _   \n" +
	" | |__ (_)______ _  __ _  ___ _ __ | |_ \n" +
	" | '_ \\| |_  / _` |/ _` |/ _ \\ '_ \\| __|\n" +
	" | |_) | |/ / (_| | (_| |  __/ | | | |_ \n" +
	" |_.__/|_/___\\__,_|\\__, |\\___|_| |_|\\__|\n" +
	"                   |___/                "

// ShouldCollapseBanner returns true when terminal width < 80 cols, height < 20, or user toggled collapse.
func ShouldCollapseBanner(width, height int, userCollapsed bool) bool {
	if userCollapsed {
		return true
	}
	if width > 0 && width < BannerCollapseWidth {
		return true
	}
	if height > 0 && height < 20 {
		return true
	}
	return false
}

// RenderBanner renders either the full ASCII banner (>=80 cols) or a compact 1-line header (<80 cols).
func RenderBanner(width, height int, userCollapsed bool, provider, model string) string {
	meta := "Small-Business Ops Agent"
	if provider != "" {
		if model != "" {
			meta = fmt.Sprintf("%s/%s", provider, model)
		} else {
			meta = provider
		}
	}
	if ShouldCollapseBanner(width, height, userCollapsed) {
		line := fmt.Sprintf("bizagent | %s | Ctrl+B: banner | Esc: cancel | Ctrl+C: quit", meta)
		if width > 4 && len(line) > width-2 {
			line = line[:width-2]
		}
		return line
	}
	var b strings.Builder
	b.WriteString(asciiLogo)
	b.WriteString("\n  ")
	b.WriteString(meta)
	b.WriteString("  |  /help: commands  |  /model  |  /connect  |  Ctrl+B: banner  |  Ctrl+C: quit")
	return b.String()
}
