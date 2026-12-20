package cli_test

import (
	"testing"

	_ "github.com/charmbracelet/bubbles/textinput"
	_ "github.com/charmbracelet/bubbles/viewport"
	_ "github.com/charmbracelet/bubbletea"
	_ "github.com/charmbracelet/glamour"
	_ "github.com/charmbracelet/huh"
	_ "github.com/charmbracelet/lipgloss"
	_ "github.com/spf13/cobra"
	_ "github.com/zalando/go-keyring"

	"github.com/hermes/bizagent/cli/internal/version"
)

func TestDependenciesLinked(t *testing.T) {
	if version.Version == "" {
		t.Fatal("expected non-empty CLI version")
	}
}
