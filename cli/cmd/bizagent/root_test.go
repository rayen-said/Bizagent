package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRootSubcommandsRegistered(t *testing.T) {
	root := NewRootCmd()
	want := map[string]bool{
		"init":   false,
		"tui":    false,
		"run":    false,
		"daemon": false,
	}
	for _, sub := range root.Commands() {
		if _, ok := want[sub.Name()]; ok {
			want[sub.Name()] = true
		}
	}
	for name, found := range want {
		if !found {
			t.Errorf("expected subcommand %q to be registered on root command", name)
		}
	}

	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetArgs([]string{"--help"})
	if err := root.Execute(); err != nil {
		t.Fatalf("root --help failed: %v", err)
	}
	out := buf.String()
	for _, expected := range []string{"init", "tui", "run", "daemon", "--no-icons", "--home"} {
		if !strings.Contains(out, expected) {
			t.Errorf("expected help output to mention %q, got:\n%s", expected, out)
		}
	}
}
