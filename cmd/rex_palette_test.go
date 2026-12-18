package cmd

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/odyssey/agenc/internal/config"
)

type rexPaletteHarness struct {
	runner     *fakeRexRunner
	dispatched [][3]string
	waited     int
	stdout     bytes.Buffer
	stderr     bytes.Buffer
	p          rexPalette
}

func newRexPaletteHarness(t *testing.T) *rexPaletteHarness {
	t.Helper()
	h := &rexPaletteHarness{runner: &fakeRexRunner{}}
	h.p = rexPalette{
		agencDirpath:   "",
		agencPath:      "/opt/agenc/bin/agenc",
		environ:        []string{"PATH=/caller/bin", "REX_BLOCK=block:layer"},
		runner:         h.runner,
		resolveMission: func(block string) string { return "" },
		unread:         func() int { return 0 },
		dispatch: func(name, block, session string) error {
			h.dispatched = append(h.dispatched, [3]string{name, block, session})
			return nil
		},
		waitForEnter: func() { h.waited++ },
		stdout:       &h.stdout,
		stderr:       &h.stderr,
	}
	return h
}

func TestRexPaletteEntriesMatchesPaletteItems(t *testing.T) {
	rexTestDirpath(t, "")
	for _, mission := range []string{"", rexTestMissionUUID} {
		out, err := renderRexPaletteItems(mission, 0)
		if err != nil {
			t.Fatal(err)
		}
		ids := itemIDs(decodePaletteItems(t, out))
		entries, err := rexPaletteEntries(mission)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range entries {
			names = append(names, e.Name)
		}
		if len(names) == 0 || !slices.Equal(ids, names) {
			t.Errorf("mission %q: items %v != entries %v", mission, ids, names)
		}
	}
}

func TestRexPaletteOpenLayerUsesCallerFlags(t *testing.T) {
	h := newRexPaletteHarness(t)
	if err := h.p.open("block:abc", "session:xyz"); err != nil {
		t.Fatal(err)
	}
	if len(h.runner.calls) != 1 || h.runner.calls[0] != "layer:block:abc" {
		t.Fatalf("calls = %v, want one layer over block:abc", h.runner.calls)
	}
	want := []string{"/opt/agenc/bin/agenc", "rex", "palette", "--block", "block:abc", "--session", "session:xyz", "--in-layer"}
	if !slices.Equal(h.runner.argvs[0], want) {
		t.Errorf("argv = %v, want %v", h.runner.argvs[0], want)
	}
	if h.runner.envs[0]["PATH"] != "/caller/bin" {
		t.Errorf("env PATH = %q, want the caller's", h.runner.envs[0]["PATH"])
	}
}

func TestRexPaletteOpenWithoutBlockNeedsTab(t *testing.T) {
	h := newRexPaletteHarness(t)
	err := h.p.open("", "session:xyz")
	if err == nil || err.Error() != errRexNeedsTab("palette").Error() {
		t.Errorf("err = %v, want %v", err, errRexNeedsTab("palette"))
	}
	if len(h.runner.calls) != 0 {
		t.Errorf("opened a layer without a block: %v", h.runner.calls)
	}
}

func TestRexPaletteInLayerDispatchesCallerBlock(t *testing.T) {
	rexTestDirpath(t, "")
	t.Setenv("REX_BLOCK", "block:layer")
	h := newRexPaletteHarness(t)
	h.p.pick = func(entries []config.ResolvedPaletteCommand, unread int) (string, error) {
		return "showNotifications", nil
	}
	if err := h.p.inLayer("block:abc", "session:xyz"); err != nil {
		t.Fatal(err)
	}
	want := [][3]string{{"showNotifications", "block:abc", "session:xyz"}}
	if len(h.dispatched) != 1 || h.dispatched[0] != want[0] {
		t.Errorf("dispatched = %v, want %v", h.dispatched, want)
	}
	if h.waited != 0 {
		t.Errorf("waited for Enter after a clean dispatch")
	}
}

// A command that creates a mission says so in the layer before it starts, so
// the person sees why the layer waits; any other command prints nothing.
func TestRexPaletteInLayerSaysStartingOnlyForCreates(t *testing.T) {
	rexTestDirpath(t, "")
	for _, tc := range []struct {
		name string
		want string
	}{
		{"quickClaude", "Starting mission…\n"},
		{"showNotifications", ""},
	} {
		h := newRexPaletteHarness(t)
		h.p.pick = func([]config.ResolvedPaletteCommand, int) (string, error) { return tc.name, nil }
		h.p.dispatch = func(name, block, session string) error {
			if name == "quickClaude" && h.stdout.String() != tc.want {
				t.Errorf("dispatched before printing the starting line: stdout = %q", h.stdout.String())
			}
			h.dispatched = append(h.dispatched, [3]string{name, block, session})
			return nil
		}
		if err := h.p.inLayer("block:abc", "session:xyz"); err != nil {
			t.Fatal(err)
		}
		if h.stdout.String() != tc.want || len(h.dispatched) != 1 {
			t.Errorf("%s: stdout = %q, want %q; dispatched %v", tc.name, h.stdout.String(), tc.want, h.dispatched)
		}
	}
}

// The layer's dispatcher drops the location JSON a create prints: nothing in
// the layer reads it, and it would only flash on screen before the layer closes.
func TestRexLayerDispatcherDiscardsLocation(t *testing.T) {
	h := newRexDispatchHarness(t, "", nil)
	if err := rexLayerDispatcher(h.d).dispatch("quickClaude", "block:abc", "sess"); err != nil {
		t.Fatal(err)
	}
	if len(h.created) != 1 {
		t.Fatalf("created = %+v, want one mission", h.created)
	}
	if h.stdout.Len() != 0 {
		t.Errorf("layer dispatch printed %q, want nothing", h.stdout.String())
	}
}

func TestRexPaletteInLayerCancelIsSilent(t *testing.T) {
	rexTestDirpath(t, "")
	h := newRexPaletteHarness(t)
	h.p.pick = func(entries []config.ResolvedPaletteCommand, unread int) (string, error) {
		return "", errRexPaletteCancelled
	}
	if err := h.p.inLayer("block:abc", "session:xyz"); err != nil {
		t.Errorf("cancel returned %v", err)
	}
	if len(h.dispatched) != 0 || h.waited != 0 || h.stderr.Len() != 0 {
		t.Errorf("cancel was not silent: %v waited=%d stderr=%q", h.dispatched, h.waited, h.stderr.String())
	}
}

func TestRexPaletteInLayerShowsErrorsAndWaits(t *testing.T) {
	rexTestDirpath(t, "")
	wantMsg := map[string]string{"fzf missing": "fzf is not on the PATH", "dispatch fails": "split refused"}
	for name, setup := range map[string]func(h *rexPaletteHarness){
		"fzf missing": func(h *rexPaletteHarness) {
			h.p.pick = func([]config.ResolvedPaletteCommand, int) (string, error) {
				return "", errors.New("fzf is not on the PATH")
			}
		},
		"dispatch fails": func(h *rexPaletteHarness) {
			h.p.pick = func([]config.ResolvedPaletteCommand, int) (string, error) { return "x", nil }
			h.p.dispatch = func(string, string, string) error { return errors.New("split refused") }
		},
	} {
		h := newRexPaletteHarness(t)
		setup(h)
		if err := h.p.inLayer("block:abc", "session:xyz"); err == nil {
			t.Errorf("%s: want an error so the layer exits 1", name)
		}
		if h.waited != 1 {
			t.Errorf("%s: waited %d times, want 1", name, h.waited)
		}
		lines := strings.Split(strings.TrimSuffix(h.stderr.String(), "\n"), "\n")
		if len(lines) != 2 || lines[0] != wantMsg[name] || lines[1] != "Press Enter to close." {
			t.Errorf("%s: stderr = %q, want %q then the Enter prompt", name, h.stderr.String(), wantMsg[name])
		}
		if strings.Contains(h.stderr.String(), ".go:") || strings.Contains(h.stderr.String(), "goroutine") {
			t.Errorf("%s: stderr has stack-frame text: %q", name, h.stderr.String())
		}
	}
}

func TestRexPaletteLineShowsRexKeys(t *testing.T) {
	cases := []struct {
		binding, want string
	}{
		{"-n C-p", "(ctrl+p)"},
		{"-T agenc x", ""},
		{"x", ""},
	}
	for _, c := range cases {
		entry := config.ResolvedPaletteCommand{Name: "n", Title: "Side Shell", Description: "d", TmuxKeybinding: c.binding}
		line := formatRexPaletteEntryLineForPicker(entry)
		plain, _, _ := strings.Cut(stripAnsiForTest(line), "\t")
		if strings.Contains(line, "prefix") || strings.Contains(plain, "prefix") || strings.Contains(line, "C-p") {
			t.Errorf("%q: tmux notation leaked: %q / %q", c.binding, line, plain)
		}
		if c.want != "" && (!strings.Contains(line, c.want) || !strings.HasSuffix(plain, c.want)) {
			t.Errorf("%q: line %q / plain %q lack %q", c.binding, line, plain, c.want)
		}
		if c.want == "" && plain != "Side Shell" {
			t.Errorf("%q: plain title = %q, want bare title", c.binding, plain)
		}
	}
}

func stripAnsiForTest(s string) string {
	return regexp.MustCompile("\x1b\\[[0-9;]*m").ReplaceAllString(s, "")
}

// fakeFzfPath writes an executable fzf with the given shell body into a new
// directory and returns the directory, to be the whole PATH of a test.
func fakeFzfPath(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(dir, "fzf"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestPickWithFzfExitCodes(t *testing.T) {
	entries := []config.ResolvedPaletteCommand{{Name: "a", Title: "A"}}
	for _, code := range []string{"130", "1"} {
		t.Run("exit "+code+" is a cancel", func(t *testing.T) {
			t.Setenv("PATH", fakeFzfPath(t, "/bin/cat >/dev/null; exit "+code))
			name, err := pickWithFzf(entries, 0)
			if !errors.Is(err, errRexPaletteCancelled) || name != "" {
				t.Errorf("got (%q, %v), want a cancel", name, err)
			}
		})
	}
	t.Run("another exit code is a failure", func(t *testing.T) {
		t.Setenv("PATH", fakeFzfPath(t, "/bin/cat >/dev/null; exit 2"))
		_, err := pickWithFzf(entries, 0)
		if err == nil || errors.Is(err, errRexPaletteCancelled) {
			t.Errorf("err = %v, want a real failure", err)
		}
	})
	t.Run("a missing fzf says so", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		_, err := pickWithFzf(entries, 0)
		if err == nil || !strings.Contains(err.Error(), "needs fzf") {
			t.Errorf("err = %v, want the missing-fzf message", err)
		}
	})
}

// TestPickWithFzfMapsByNameNotTitle checks two entries that look the same to
// the person still dispatch the one they chose.
func TestPickWithFzfMapsByNameNotTitle(t *testing.T) {
	entries := []config.ResolvedPaletteCommand{
		{Name: "deploy_one", Title: "Deploy", TmuxKeybinding: "x"},
		{Name: "deploy_two", Title: "Deploy", TmuxKeybinding: "y"},
	}
	// The fake picks the last line fzf was given, as fzf would print it.
	t.Setenv("PATH", fakeFzfPath(t, `esc=$(printf '\033'); /usr/bin/tail -n 1 | /usr/bin/sed "s/$esc\[[0-9;]*m//g"`))
	name, err := pickWithFzf(entries, 0)
	if err != nil {
		t.Fatal(err)
	}
	if name != "deploy_two" {
		t.Errorf("name = %q, want deploy_two", name)
	}
}

// TestRexPaletteOpenLayerCarriesEditor: the fzf palette's layer dispatches
// from its own environment, so the caller's EDITOR must reach it too.
func TestRexPaletteOpenLayerCarriesEditor(t *testing.T) {
	h := newRexPaletteHarness(t)
	h.p.environ = append(h.p.environ, "EDITOR=/opt/ed -s")
	if err := h.p.open("block:abc", "session:xyz"); err != nil {
		t.Fatal(err)
	}
	if got := h.runner.envs[0]["EDITOR"]; got != "/opt/ed -s" {
		t.Errorf("layer EDITOR = %q, want the caller's", got)
	}
}
