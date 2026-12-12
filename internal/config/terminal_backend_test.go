package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeRawConfig writes config.yml verbatim under a fresh agenc dir, so a test
// can exercise values the typed writer would never produce.
func writeRawConfig(t *testing.T, body string) string {
	t.Helper()
	tmpDir := t.TempDir()
	configDirpath := filepath.Join(tmpDir, ConfigDirname)
	if err := os.MkdirAll(configDirpath, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(GetConfigFilepath(tmpDir), []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	return tmpDir
}

func TestTerminalBackend_DefaultsToTmux(t *testing.T) {
	cfg := &AgencConfig{}
	if got := cfg.GetTerminalBackend(); got != TerminalBackendTmux {
		t.Errorf("expected default %q, got %q", TerminalBackendTmux, got)
	}
}

func TestTerminalBackend_RoundTrip(t *testing.T) {
	for _, v := range []string{TerminalBackendTmux, TerminalBackendRex} {
		t.Run(v, func(t *testing.T) {
			tmpDir := t.TempDir()
			if err := os.MkdirAll(filepath.Join(tmpDir, ConfigDirname), 0755); err != nil {
				t.Fatal(err)
			}
			if err := WriteAgencConfig(tmpDir, &AgencConfig{TerminalBackend: v}, nil); err != nil {
				t.Fatalf("WriteAgencConfig failed: %v", err)
			}
			data, err := os.ReadFile(GetConfigFilepath(tmpDir))
			if err != nil {
				t.Fatal(err)
			}
			if want := "terminalBackend: " + v; !containsLine(string(data), want) {
				t.Errorf("expected %q in written config, got:\n%s", want, data)
			}
			got, _, err := ReadAgencConfig(tmpDir)
			if err != nil {
				t.Fatalf("ReadAgencConfig failed: %v", err)
			}
			if got.TerminalBackend != v || got.GetTerminalBackend() != v {
				t.Errorf("expected %q after round trip, got field %q, getter %q", v, got.TerminalBackend, got.GetTerminalBackend())
			}
		})
	}
}

func TestTerminalBackend_RejectsUnknownOnRead(t *testing.T) {
	tmpDir := writeRawConfig(t, "terminalBackend: screen\n")
	if _, _, err := ReadAgencConfig(tmpDir); err == nil {
		t.Fatal("expected ReadAgencConfig to reject terminalBackend 'screen'")
	}
}

func TestValidateTerminalBackend(t *testing.T) {
	tests := []struct {
		v       string
		wantErr bool
	}{
		{v: "tmux", wantErr: false},
		{v: "rex", wantErr: false},
		{v: "", wantErr: true},
		{v: "Rex", wantErr: true},
		{v: "screen", wantErr: true},
	}
	for _, tt := range tests {
		err := ValidateTerminalBackend(tt.v)
		if (err != nil) != tt.wantErr {
			t.Errorf("ValidateTerminalBackend(%q) error = %v, wantErr %v", tt.v, err, tt.wantErr)
		}
	}
}

func containsLine(text, line string) bool {
	for _, l := range strings.Split(text, "\n") {
		if l == line {
			return true
		}
	}
	return false
}
