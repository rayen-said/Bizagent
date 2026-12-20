package theme

import "testing"

func TestAdaptivePaletteHasDistinctLightAndDarkValues(t *testing.T) {
	p := DefaultPalette()
	pairs := []struct {
		name  string
		light string
		dark  string
	}{
		{"Brand", p.Brand.Light, p.Brand.Dark},
		{"Muted", p.Muted.Light, p.Muted.Dark},
		{"User", p.User.Light, p.User.Dark},
		{"Assistant", p.Assistant.Light, p.Assistant.Dark},
		{"ToolRun", p.ToolRun.Light, p.ToolRun.Dark},
		{"ToolOK", p.ToolOK.Light, p.ToolOK.Dark},
		{"Warning", p.Warning.Light, p.Warning.Dark},
		{"Error", p.Error.Light, p.Error.Dark},
		{"Border", p.Border.Light, p.Border.Dark},
		{"StatusBg", p.StatusBg.Light, p.StatusBg.Dark},
		{"StatusFg", p.StatusFg.Light, p.StatusFg.Dark},
	}
	for _, pair := range pairs {
		if pair.light == "" || pair.dark == "" {
			t.Errorf("%s adaptive color missing light or dark value", pair.name)
		}
		if pair.light == pair.dark {
			t.Errorf("%s adaptive color should differ between light and dark themes (%q)", pair.name, pair.light)
		}
	}
}

func TestNoIconsAreStrictlyASCIIAndSelectsASCIIStyle(t *testing.T) {
	th := New(true)
	all := []string{
		th.Icons.Bullet,
		th.Icons.Prompt,
		th.Icons.Success,
		th.Icons.Error,
		th.Icons.Running,
		th.Icons.Warning,
		th.Icons.Assistant,
		th.Border.Top,
		th.Border.Bottom,
		th.Border.Left,
		th.Border.Right,
		th.Border.TopLeft,
		th.Border.TopRight,
		th.Border.BottomLeft,
		th.Border.BottomRight,
	}
	for _, s := range all {
		for _, r := range s {
			if r > 127 {
				t.Errorf("non-ASCII rune %U found in --no-icons theme token %q", r, s)
			}
		}
	}

	if got := GlamourStyle(true, true); got != "ascii" {
		t.Fatalf("expected ascii Glamour style with noIcons=true, got %q", got)
	}
	if got := GlamourStyle(false, true); got != "dark" {
		t.Fatalf("expected dark Glamour style, got %q", got)
	}
	if got := GlamourStyle(false, false); got != "light" {
		t.Fatalf("expected light Glamour style, got %q", got)
	}
}
