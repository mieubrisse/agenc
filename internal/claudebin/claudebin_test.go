package claudebin

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// isolate gives the test an empty HOME and PATH, clears AGENC_CLAUDE_BIN, and
// swaps the fallback list for one under the temporary HOME, so nothing the
// machine running the tests has installed can satisfy a lookup. It returns
// the temporary HOME.
func isolate(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", "")
	t.Setenv(EnvVar, "")

	orig := fallbackLocations
	fallbackLocations = func(home string) []string {
		return []string{
			filepath.Join(home, ".local", "bin", "claude"),
			filepath.Join(home, "sys1", "claude"),
			filepath.Join(home, "sys2", "claude"),
			filepath.Join(home, ".claude", "local", "claude"),
		}
	}
	t.Cleanup(func() { fallbackLocations = orig })
	return home
}

// writeExe writes an executable stand-in claude at path, creating its
// directory, and returns path.
func writeExe(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestResolveSourcesInOrder(t *testing.T) {
	type setup struct {
		env, config, pathDir, fallback bool
	}
	tests := []struct {
		name       string
		setup      setup
		wantSource string
		wantFile   string // relative to the temporary HOME
	}{
		{"env wins over everything", setup{true, true, true, true}, SourceEnv, "env/claude"},
		{"config wins over PATH and fallback", setup{false, true, true, true}, SourceConfig, "config/claude"},
		{"PATH wins over fallback", setup{false, false, true, true}, SourcePATH, "pathdir/claude"},
		{"fallback when nothing else", setup{false, false, false, true}, SourceFallback, ".local/bin/claude"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := isolate(t)
			configured := ""
			if tt.setup.env {
				t.Setenv(EnvVar, writeExe(t, filepath.Join(home, "env", "claude")))
			}
			if tt.setup.config {
				configured = writeExe(t, filepath.Join(home, "config", "claude"))
			}
			if tt.setup.pathDir {
				writeExe(t, filepath.Join(home, "pathdir", "claude"))
				t.Setenv("PATH", filepath.Join(home, "pathdir"))
			}
			if tt.setup.fallback {
				writeExe(t, filepath.Join(home, ".local", "bin", "claude"))
			}

			got, err := Resolve(configured)
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			want := Result{Path: filepath.Join(home, tt.wantFile), Source: tt.wantSource}
			if got != want {
				t.Errorf("Resolve = %+v, want %+v", got, want)
			}
		})
	}
}

func TestResolveFallbackOrder(t *testing.T) {
	home := isolate(t)
	// Only the last two fallbacks exist; the earlier of them must win.
	writeExe(t, filepath.Join(home, "sys2", "claude"))
	writeExe(t, filepath.Join(home, ".claude", "local", "claude"))

	got, err := Resolve("")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if want := filepath.Join(home, "sys2", "claude"); got.Path != want || got.Source != SourceFallback {
		t.Errorf("Resolve = %+v, want %s from fallback", got, want)
	}
}

func TestResolveSkipsNonExecutableFallback(t *testing.T) {
	home := isolate(t)
	first := filepath.Join(home, ".local", "bin", "claude")
	writeExe(t, first)
	if err := os.Chmod(first, 0o644); err != nil {
		t.Fatal(err)
	}
	writeExe(t, filepath.Join(home, "sys1", "claude"))

	got, err := Resolve("")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if want := filepath.Join(home, "sys1", "claude"); got.Path != want {
		t.Errorf("Resolve = %+v, want %s", got, want)
	}
}

func TestFallbackLocationsAreTheDocumentedFour(t *testing.T) {
	got := fallbackLocations("/h")
	want := []string{
		"/h/.local/bin/claude",
		"/opt/homebrew/bin/claude",
		"/usr/local/bin/claude",
		"/h/.claude/local/claude",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("fallbackLocations = %v, want %v", got, want)
	}
}

func TestResolveOverrideErrors(t *testing.T) {
	tests := []struct {
		name     string
		viaEnv   bool
		value    func(home string) string
		wantText []string
	}{
		{
			name:     "config override missing",
			value:    func(home string) string { return filepath.Join(home, "nope", "claude") },
			wantText: []string{"claudeBinary", "nope/claude", "does not exist"},
		},
		{
			name:     "env override missing",
			viaEnv:   true,
			value:    func(home string) string { return filepath.Join(home, "nope", "claude") },
			wantText: []string{EnvVar, "nope/claude", "does not exist"},
		},
		{
			name: "config override not executable",
			value: func(home string) string {
				p := writeExe(t, filepath.Join(home, "noexec", "claude"))
				if err := os.Chmod(p, 0o644); err != nil {
					t.Fatal(err)
				}
				return p
			},
			wantText: []string{"claudeBinary", "noexec/claude", "not executable"},
		},
		{
			name:     "config override is a directory",
			value:    func(home string) string { return home },
			wantText: []string{"claudeBinary", "not executable"},
		},
		{
			name:     "config override relative",
			value:    func(string) string { return "bin/claude" },
			wantText: []string{"claudeBinary", "bin/claude", "absolute"},
		},
		{
			name:     "env override relative",
			viaEnv:   true,
			value:    func(string) string { return "claude" },
			wantText: []string{EnvVar, "absolute"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := isolate(t)
			// A working claude on PATH and in a fallback proves a bad
			// override never falls through to them.
			writeExe(t, filepath.Join(home, "pathdir", "claude"))
			t.Setenv("PATH", filepath.Join(home, "pathdir"))
			writeExe(t, filepath.Join(home, ".local", "bin", "claude"))

			configured := ""
			if tt.viaEnv {
				t.Setenv(EnvVar, tt.value(home))
			} else {
				configured = tt.value(home)
			}
			got, err := Resolve(configured)
			if err == nil {
				t.Fatalf("Resolve = %+v, want an error", got)
			}
			for _, w := range tt.wantText {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not contain %q", err.Error(), w)
				}
			}
		})
	}
}

func TestResolveEmptyOverridesAreIgnored(t *testing.T) {
	home := isolate(t)
	t.Setenv(EnvVar, "")
	writeExe(t, filepath.Join(home, "pathdir", "claude"))
	t.Setenv("PATH", filepath.Join(home, "pathdir"))

	got, err := Resolve("")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got.Source != SourcePATH {
		t.Errorf("Source = %q, want %q", got.Source, SourcePATH)
	}
}

func TestResolveExpandsTilde(t *testing.T) {
	for _, viaEnv := range []bool{false, true} {
		name := "config"
		if viaEnv {
			name = "env"
		}
		t.Run(name, func(t *testing.T) {
			home := isolate(t)
			want := writeExe(t, filepath.Join(home, "tools", "claude"))
			configured := ""
			if viaEnv {
				t.Setenv(EnvVar, "~/tools/claude")
			} else {
				configured = "~/tools/claude"
			}
			got, err := Resolve(configured)
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			if got.Path != want {
				t.Errorf("Path = %q, want %q", got.Path, want)
			}
		})
	}
}

func TestResolveNotFoundErrorNamesEverythingTried(t *testing.T) {
	home := isolate(t)
	searched := filepath.Join(home, "empty1") + string(os.PathListSeparator) + filepath.Join(home, "empty2")
	t.Setenv("PATH", searched)

	_, err := Resolve("")
	if err == nil {
		t.Fatal("Resolve succeeded, want an error")
	}
	msg := err.Error()
	wants := append([]string{searched, "claudeBinary", "agenc server restart", "shellPathMode", "shell's startup files"}, fallbackLocations(home)...)
	for _, w := range wants {
		if !strings.Contains(msg, w) {
			t.Errorf("error does not contain %q:\n%s", w, msg)
		}
	}
	for _, unwanted := range []string{"agenc server stop", "then any agenc command"} {
		if strings.Contains(msg, unwanted) {
			t.Errorf("error still contains %q:\n%s", unwanted, msg)
		}
	}
}

func TestResolveNotFoundWithEmptyPATH(t *testing.T) {
	isolate(t)
	_, err := Resolve("")
	if err == nil {
		t.Fatal("Resolve succeeded, want an error")
	}
	if !strings.Contains(err.Error(), "PATH searched: (empty)") {
		t.Errorf("error does not say PATH was empty:\n%s", err.Error())
	}
}

func TestFallbackLocationsWithoutHomeAreTheAbsoluteTwo(t *testing.T) {
	got := fallbackLocations("")
	want := []string{"/opt/homebrew/bin/claude", "/usr/local/bin/claude"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("fallbackLocations(\"\") = %v, want %v", got, want)
	}
}

// withUnknownHome unsets HOME and points the fallback list at sysDir for the
// absolute entries, mirroring the real list's shape: home-relative entries
// only when home is known.
func withUnknownHome(t *testing.T, sysDir string) {
	t.Helper()
	isolate(t)
	t.Setenv("HOME", "")
	orig := fallbackLocations
	fallbackLocations = func(home string) []string {
		var locs []string
		if home != "" {
			locs = append(locs, filepath.Join(home, ".local", "bin", "claude"))
		}
		locs = append(locs, filepath.Join(sysDir, "sys1", "claude"), filepath.Join(sysDir, "sys2", "claude"))
		if home != "" {
			locs = append(locs, filepath.Join(home, ".claude", "local", "claude"))
		}
		return locs
	}
	t.Cleanup(func() { fallbackLocations = orig })
}

func TestResolveTriesAbsoluteFallbacksWhenHomeIsUnknown(t *testing.T) {
	sysDir := t.TempDir()
	withUnknownHome(t, sysDir)
	want := writeExe(t, filepath.Join(sysDir, "sys2", "claude"))

	got, err := Resolve("")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got.Path != want || got.Source != SourceFallback {
		t.Errorf("Resolve = %+v, want %s from fallback", got, want)
	}
}

func TestResolveNotFoundWithUnknownHomeNamesWhatWasAndWasNotTried(t *testing.T) {
	sysDir := t.TempDir()
	withUnknownHome(t, sysDir)

	_, err := Resolve("")
	if err == nil {
		t.Fatal("Resolve succeeded, want an error")
	}
	msg := err.Error()
	for _, w := range []string{
		"Also tried: " + filepath.Join(sysDir, "sys1", "claude") + ", " + filepath.Join(sysDir, "sys2", "claude"),
		"~/.local/bin/claude",
		"~/.claude/local/claude",
		"home directory is unknown",
	} {
		if !strings.Contains(msg, w) {
			t.Errorf("error does not contain %q:\n%s", w, msg)
		}
	}
}

// A pinned path outranks the environment and config, and is checked like any
// explicit setting: absolute, existing, executable, never falling through.
func TestLookupPinnedWins(t *testing.T) {
	home := isolate(t)
	pinned := writeExe(t, filepath.Join(home, "pinned", "claude"))
	t.Setenv(EnvVar, writeExe(t, filepath.Join(home, "env", "claude")))
	configured := writeExe(t, filepath.Join(home, "config", "claude"))

	got, err := Lookup{Pinned: pinned, Configured: configured}.Resolve()
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if want := (Result{Path: pinned, Source: SourcePinned}); got != want {
		t.Errorf("Resolve = %+v, want %+v", got, want)
	}
}

// A pinned path that has gone says so, naming the server's pin rather than a
// variable or config key the user never set.
func TestLookupPinnedMissingNamesThePin(t *testing.T) {
	home := isolate(t)
	writeExe(t, filepath.Join(home, ".local", "bin", "claude"))
	missing := filepath.Join(home, "gone", "claude")

	_, err := Lookup{Pinned: missing}.Resolve()
	if err == nil {
		t.Fatal("Resolve succeeded, want an error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "AgenC server") || !strings.Contains(msg, missing) {
		t.Errorf("error does not name the server's pin and %q: %v", missing, msg)
	}
	if strings.Contains(msg, "claudeBinary in config.yml") || strings.Contains(msg, "the "+EnvVar+" environment variable") {
		t.Errorf("error blames a source the user did not set: %v", msg)
	}
}

// Without a pin, Lookup is Resolve(Configured).
func TestLookupUnpinnedIsResolve(t *testing.T) {
	home := isolate(t)
	configured := writeExe(t, filepath.Join(home, "config", "claude"))
	got, err := Lookup{Configured: configured}.Resolve()
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if want := (Result{Path: configured, Source: SourceConfig}); got != want {
		t.Errorf("Resolve = %+v, want %+v", got, want)
	}
}
