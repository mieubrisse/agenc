package cmd

import (
	"testing"

	"github.com/odyssey/agenc/internal/config"
)

func TestConfigClaudeBinaryGetSetUnset(t *testing.T) {
	cfg := &config.AgencConfig{}

	if got, err := getConfigValue(t.TempDir(), cfg, "claudeBinary"); err != nil || got != "unset" {
		t.Fatalf("get before set = (%q, %v), want (\"unset\", nil)", got, err)
	}

	if err := setConfigValue(cfg, "claudeBinary", "relative/claude"); err == nil {
		t.Error("set accepted a relative path")
	}

	// A path that does not exist yet is accepted: the resolver reports it
	// at use, and `agenc doctor` names it.
	if err := setConfigValue(cfg, "claudeBinary", "/nonexistent/claude"); err != nil {
		t.Fatalf("set absolute path: %v", err)
	}
	if got, err := getConfigValue(t.TempDir(), cfg, "claudeBinary"); err != nil || got != "/nonexistent/claude" {
		t.Errorf("get after set = (%q, %v)", got, err)
	}

	if err := unsetConfigValue(cfg, "claudeBinary"); err != nil {
		t.Fatalf("unset: %v", err)
	}
	if cfg.ClaudeBinary != "" {
		t.Errorf("ClaudeBinary after unset = %q, want empty", cfg.ClaudeBinary)
	}
}

func TestConfigClaudeBinaryIsASupportedKey(t *testing.T) {
	for _, k := range supportedConfigKeys {
		if k == "claudeBinary" {
			return
		}
	}
	t.Error("claudeBinary missing from supportedConfigKeys")
}
