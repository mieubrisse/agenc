package mission

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/odyssey/agenc/internal/claudebin"
)

// TestBuildClaudeCmdUsesConfiguredClaudeBinary pins that BuildClaudeCmd runs
// the claudeBinary its caller passes, which is how a daemon with a short PATH
// still starts claude.
func TestBuildClaudeCmdUsesConfiguredClaudeBinary(t *testing.T) {
	t.Setenv("AGENC_CLAUDE_BIN", "")
	t.Setenv("PATH", "")
	configured := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(configured, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	cmd, err := BuildClaudeCmd(t.TempDir(), "test-mission-uuid", t.TempDir(), nil, nil, nil, claudebin.Lookup{Configured: configured})
	if err != nil {
		t.Fatalf("BuildClaudeCmd: %v", err)
	}
	if cmd.Path != configured {
		t.Errorf("cmd.Path = %q, want %q", cmd.Path, configured)
	}
}

// TestBuildClaudeCmdReportsABadConfiguredClaudeBinary pins that a claudeBinary
// pointing nowhere fails the spawn and names the key, rather than falling
// through to PATH.
func TestBuildClaudeCmdReportsABadConfiguredClaudeBinary(t *testing.T) {
	withFakeClaudeOnPath(t)
	missing := filepath.Join(t.TempDir(), "nope", "claude")

	_, err := BuildClaudeCmd(t.TempDir(), "test-mission-uuid", t.TempDir(), nil, nil, nil, claudebin.Lookup{Configured: missing})
	if err == nil {
		t.Fatal("BuildClaudeCmd succeeded, want an error")
	}
	if !strings.Contains(err.Error(), "claudeBinary") || !strings.Contains(err.Error(), missing) {
		t.Errorf("error does not name claudeBinary and %q:\n%v", missing, err)
	}
}
