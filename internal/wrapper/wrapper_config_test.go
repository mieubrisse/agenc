package wrapper

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/odyssey/agenc/internal/claudebin"
	"github.com/odyssey/agenc/internal/config"
)

func writeWrapperTestConfig(t *testing.T, agencDirpath string, configYAML string) {
	t.Helper()
	configFilepath := config.GetConfigFilepath(agencDirpath)
	if err := os.MkdirAll(filepath.Dir(configFilepath), 0755); err != nil {
		t.Fatalf("failed to create config dir: %v", err)
	}
	if err := os.WriteFile(configFilepath, []byte(configYAML), 0644); err != nil {
		t.Fatalf("failed to write config: %v", err)
	}
}

// A config that fails to load must stop the wrapper. Spawning anyway would drop
// the claudeArgs chain, and with it the default model, without a sound.
func TestNewWrapperRefusesAConfigThatFailsToLoad(t *testing.T) {
	agencDirpath := t.TempDir()
	writeWrapperTestConfig(t, agencDirpath, "defaultModel: opus\n")

	_, err := NewWrapper(agencDirpath, "test-mission-uuid", "", "", nil, nil)
	if err == nil {
		t.Fatal("expected NewWrapper to fail on a config that still sets defaultModel")
	}
	if !strings.Contains(err.Error(), "defaultModel") {
		t.Fatalf("expected the error to name the retired key, got: %v", err)
	}
}

// The config chain comes first and the mission's own args after it, so the
// mission's flag wins by Claude's last-wins resolution.
func TestNewWrapperPutsConfigArgsBeforeMissionArgs(t *testing.T) {
	agencDirpath := t.TempDir()
	writeWrapperTestConfig(t, agencDirpath, "claudeArgs:\n  - --model\n  - opus\n")

	w, err := NewWrapper(agencDirpath, "test-mission-uuid", "", "", []string{"--model", "haiku"}, nil)
	if err != nil {
		t.Fatalf("NewWrapper failed: %v", err)
	}
	expected := []string{"--model", "opus", "--model", "haiku"}
	if !reflect.DeepEqual(w.claudeSpawnArgs, expected) {
		t.Fatalf("expected %v, got %v", expected, w.claudeSpawnArgs)
	}
}

// The wrapper carries config's claudeBinary to every spawn, so a daemon whose
// PATH lacks claude still starts the binary the user named.
func TestNewWrapperCarriesConfiguredClaudeBinary(t *testing.T) {
	agencDirpath := t.TempDir()
	writeWrapperTestConfig(t, agencDirpath, "claudeBinary: /opt/claude/bin/claude\n")

	w, err := NewWrapper(agencDirpath, "test-mission-uuid", "", "", nil, nil)
	if err != nil {
		t.Fatalf("NewWrapper failed: %v", err)
	}
	if w.claude.Configured != "/opt/claude/bin/claude" {
		t.Fatalf("claude.Configured = %q, want %q", w.claude.Configured, "/opt/claude/bin/claude")
	}
}

// The configured claudeBinary reaches the built command: with PATH empty, the
// stand-in named in config is what runs.
func TestBuildHeadlessClaudeCmdRunsConfiguredClaudeBinary(t *testing.T) {
	t.Setenv("AGENC_CLAUDE_BIN", "")
	t.Setenv("PATH", "")
	standIn := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(standIn, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	agencDirpath := t.TempDir()
	writeWrapperTestConfig(t, agencDirpath, "claudeBinary: "+standIn+"\n")

	w, err := NewWrapper(agencDirpath, "test-mission-uuid", "", "", nil, nil)
	if err != nil {
		t.Fatalf("NewWrapper failed: %v", err)
	}
	cmd, err := w.buildHeadlessClaudeCmd(false)
	if err != nil {
		t.Fatalf("buildHeadlessClaudeCmd: %v", err)
	}
	if cmd.Path != standIn {
		t.Errorf("cmd.Path = %q, want %q", cmd.Path, standIn)
	}
}

// The server pins the claude it checked in AGENC_CLAUDE_BIN. The wrapper takes
// the pin for itself and clears it, so it never reaches Claude's environment,
// the agenc commands Claude runs, or a server one of them starts.
func TestNewWrapperTakesTheServerPinAndKeepsItPrivate(t *testing.T) {
	t.Setenv("PATH", "")
	dir := t.TempDir()
	pinned := filepath.Join(dir, "pinned", "claude")
	configured := filepath.Join(dir, "configured", "claude")
	for _, p := range []string{pinned, configured} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv(claudebin.EnvVar, pinned)
	agencDirpath := t.TempDir()
	writeWrapperTestConfig(t, agencDirpath, "claudeBinary: "+configured+"\n")

	w, err := NewWrapper(agencDirpath, "test-mission-uuid", "", "", nil, nil)
	if err != nil {
		t.Fatalf("NewWrapper failed: %v", err)
	}
	if v, ok := os.LookupEnv(claudebin.EnvVar); ok {
		t.Errorf("%s still set to %q after the wrapper took it", claudebin.EnvVar, v)
	}
	cmd, err := w.buildHeadlessClaudeCmd(false)
	if err != nil {
		t.Fatalf("buildHeadlessClaudeCmd: %v", err)
	}
	if cmd.Path != pinned {
		t.Errorf("cmd.Path = %q, want the pinned %q", cmd.Path, pinned)
	}
	for _, kv := range cmd.Env {
		if strings.HasPrefix(kv, claudebin.EnvVar+"=") {
			t.Errorf("Claude's environment carries %q", kv)
		}
	}
}
