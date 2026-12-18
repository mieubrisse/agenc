package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClaudeBinary_RoundTrip(t *testing.T) {
	tmpDir := writeRawConfig(t, "")
	if err := WriteAgencConfig(tmpDir, &AgencConfig{ClaudeBinary: "~/.local/bin/claude"}, nil); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := ReadAgencConfig(tmpDir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ClaudeBinary != "~/.local/bin/claude" {
		t.Errorf("ClaudeBinary = %q, want %q", cfg.ClaudeBinary, "~/.local/bin/claude")
	}
}

func TestClaudeBinary_ParsesFromYAML(t *testing.T) {
	cfg, _, err := ReadAgencConfig(writeRawConfig(t, "claudeBinary: /opt/claude/bin/claude\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ClaudeBinary != "/opt/claude/bin/claude" {
		t.Errorf("ClaudeBinary = %q", cfg.ClaudeBinary)
	}
}

func TestValidateClaudeBinary(t *testing.T) {
	for _, ok := range []string{"/usr/local/bin/claude", "~/.local/bin/claude"} {
		if err := ValidateClaudeBinary(ok); err != nil {
			t.Errorf("ValidateClaudeBinary(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{"", "claude", "bin/claude", "~claude", "./claude"} {
		if err := ValidateClaudeBinary(bad); err == nil {
			t.Errorf("ValidateClaudeBinary(%q) = nil, want an error", bad)
		}
	}
}

// Token setup runs claude too, so it resolves it from config's claudeBinary.
func TestResolveClaudeForTokenSetupUsesConfig(t *testing.T) {
	t.Setenv("AGENC_CLAUDE_BIN", "")
	t.Setenv("PATH", "")
	claude := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(claude, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := resolveClaudeForTokenSetup(writeRawConfig(t, "claudeBinary: "+claude+"\n"))
	if err != nil {
		t.Fatalf("resolveClaudeForTokenSetup: %v", err)
	}
	if got != claude {
		t.Errorf("got %q, want %q", got, claude)
	}
}

func TestResolveClaudeForTokenSetupNamesABadOverride(t *testing.T) {
	t.Setenv("AGENC_CLAUDE_BIN", "")
	missing := filepath.Join(t.TempDir(), "nope", "claude")
	_, err := resolveClaudeForTokenSetup(writeRawConfig(t, "claudeBinary: "+missing+"\n"))
	if err == nil || !strings.Contains(err.Error(), "claudeBinary") {
		t.Errorf("err = %v, want one naming claudeBinary", err)
	}
}
