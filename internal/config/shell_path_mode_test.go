package config

import (
	"testing"

	"github.com/odyssey/agenc/internal/shellpath"
)

func TestEffectiveShellPathMode(t *testing.T) {
	tests := []struct {
		name      string
		raw       string
		isTestEnv bool
		want      shellpath.Mode
		wantErr   bool
	}{
		{"unset is interactive", "", false, shellpath.ModeInteractive, false},
		{"unset in the test env is off", "", true, shellpath.ModeOff, false},
		{"login", "login", false, shellpath.ModeLogin, false},
		{"explicit value wins in the test env", "login", true, shellpath.ModeLogin, false},
		{"off", "off", false, shellpath.ModeOff, false},
		{"bogus is an error", "bogus", false, "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := EffectiveShellPathMode(tt.raw, tt.isTestEnv)
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestReadShellPathMode(t *testing.T) {
	t.Run("missing file", func(t *testing.T) {
		got, err := ReadShellPathMode(t.TempDir())
		if err != nil || got != "" {
			t.Errorf("got (%q, %v), want (\"\", nil)", got, err)
		}
	})
	t.Run("key present", func(t *testing.T) {
		got, err := ReadShellPathMode(writeRawConfig(t, "shellPathMode: login\n"))
		if err != nil || got != "login" {
			t.Errorf("got (%q, %v), want (\"login\", nil)", got, err)
		}
	})
	t.Run("key absent", func(t *testing.T) {
		got, err := ReadShellPathMode(writeRawConfig(t, "sessionTitleMaxWords: 10\n"))
		if err != nil || got != "" {
			t.Errorf("got (%q, %v), want (\"\", nil)", got, err)
		}
	})
	t.Run("an unrelated invalid key does not error", func(t *testing.T) {
		got, err := ReadShellPathMode(writeRawConfig(t, "terminalBackend: screen\nshellPathMode: off\n"))
		if err != nil || got != "off" {
			t.Errorf("got (%q, %v), want (\"off\", nil)", got, err)
		}
	})
	t.Run("not YAML is an error", func(t *testing.T) {
		if _, err := ReadShellPathMode(writeRawConfig(t, "shellPathMode: [\n")); err == nil {
			t.Error("expected an error")
		}
	})
}

func TestShellPathMode_RoundTrip(t *testing.T) {
	tmpDir := writeRawConfig(t, "")
	if err := WriteAgencConfig(tmpDir, &AgencConfig{ShellPathMode: "login"}, nil); err != nil {
		t.Fatal(err)
	}
	got, err := ReadShellPathMode(tmpDir)
	if err != nil || got != "login" {
		t.Errorf("got (%q, %v), want (\"login\", nil)", got, err)
	}
}
