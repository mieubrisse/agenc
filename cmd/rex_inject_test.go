package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mieubrisse/stacktrace"
	"github.com/spf13/cobra"

	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/rex"
)

// restoreSilenceErrors undoes the SilenceErrors a direct RunE call sets, so
// tests do not leak it into one another.
func restoreSilenceErrors(t *testing.T) {
	t.Helper()
	inject, uninject := rexInjectCmd.SilenceErrors, rexUninjectCmd.SilenceErrors
	t.Cleanup(func() {
		rexInjectCmd.SilenceErrors, rexUninjectCmd.SilenceErrors = inject, uninject
	})
}

// TestRexInjectAndUninjectCallRexWithAutostartOff runs both commands against a
// fake rex that is the only thing on PATH, so no real Rex server can be
// reached, and checks every call carries --autostart=false.
func TestRexInjectAndUninjectCallRexWithAutostartOff(t *testing.T) {
	restoreSilenceErrors(t)
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	if err := os.Mkdir(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(tmp, "rex.log")
	initPath := filepath.Join(tmp, "rexcfg", "init.lua")
	script := `#!/bin/sh
echo "$*" >> '` + logPath + `'
case "$2" in
  config) echo '{"diagnostics": []}' ;;
  keymap) echo '{"config": {"path": "` + initPath + `"}, "bindings": [{"source": "agenc.lua:130"}]}' ;;
esac
`
	if err := os.WriteFile(filepath.Join(binDir, "rex"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)
	t.Setenv(config.TestEnvVar, "")
	t.Setenv("AGENC_DIRPATH", filepath.Join(tmp, "agenc"))
	t.Setenv("REX_CONFIG", initPath)

	writeTerminalBackend(t, filepath.Join(tmp, "agenc"), "rex")

	var out bytes.Buffer
	rexInjectCmd.SetOut(&out)
	rexUninjectCmd.SetOut(&out)
	t.Cleanup(func() {
		rexInjectCmd.SetOut(nil)
		rexUninjectCmd.SetOut(nil)
	})
	if err := runRexInject(rexInjectCmd, nil); err != nil {
		t.Fatal(err)
	}
	if err := runRexUninject(rexUninjectCmd, nil); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	calls := strings.Split(strings.TrimSpace(string(data)), "\n")
	want := []string{
		"--autostart=false config check " + initPath + " --json",
		"--autostart=false config reload --json",
		"--autostart=false keymap --json",
		"--autostart=false config reload --json",
		"--autostart=false keymap --json",
	}
	if strings.Join(calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("rex calls:\n%s\nwant:\n%s", strings.Join(calls, "\n"), strings.Join(want, "\n"))
	}
	if _, err := os.Stat(initPath); !os.IsNotExist(err) {
		t.Errorf("init.lua inject created still exists after uninject (err %v)", err)
	}
	if !strings.Contains(out.String(), "Rex reports 1 bindings from agenc.lua") {
		t.Errorf("output:\n%s", out.String())
	}
}

// writeTerminalBackend writes a config.yml holding only terminalBackend.
func writeTerminalBackend(t *testing.T, agencDirpath, backend string) {
	t.Helper()
	configFilepath := config.GetConfigFilepath(agencDirpath)
	if err := os.MkdirAll(filepath.Dir(configFilepath), 0o755); err != nil {
		t.Fatal(err)
	}
	body := ""
	if backend != "" {
		body = "terminalBackend: " + backend + "\n"
	}
	if err := os.WriteFile(configFilepath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRexInjectRefusesUnlessBackendIsRex(t *testing.T) {
	restoreSilenceErrors(t)
	tmp := t.TempDir()
	agencDirpath := filepath.Join(tmp, "agenc")
	initPath := filepath.Join(tmp, "rexcfg", "init.lua")
	t.Setenv(config.TestEnvVar, "")
	t.Setenv("AGENC_DIRPATH", agencDirpath)
	t.Setenv("REX_CONFIG", initPath)
	t.Setenv("PATH", t.TempDir())

	for _, backend := range []string{"", "tmux"} {
		writeTerminalBackend(t, agencDirpath, backend)
		err := runRexInject(rexInjectCmd, nil)
		if err == nil {
			t.Fatalf("backend %q: inject succeeded", backend)
		}
		for _, want := range []string{"agenc config set terminalBackend rex", "agenc server stop"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("backend %q: message %q lacks %q", backend, err.Error(), want)
			}
		}
		if _, statErr := os.Stat(initPath); !os.IsNotExist(statErr) {
			t.Errorf("backend %q: inject wrote %s despite refusing", backend, initPath)
		}
	}
}

func TestRexUninjectAdviceOnlyWhenInstalledAndBackendLeavesRex(t *testing.T) {
	tmp := t.TempDir()
	agencDirpath := filepath.Join(tmp, "agenc")
	initPath := filepath.Join(tmp, "rexcfg", "init.lua")
	t.Setenv(config.TestEnvVar, "")
	t.Setenv("REX_CONFIG", initPath)

	if got := rexUninjectAdvice(agencDirpath, "tmux"); got != "" {
		t.Errorf("advice with nothing installed: %q", got)
	}
	if err := os.MkdirAll(filepath.Dir(initPath), 0o755); err != nil {
		t.Fatal(err)
	}
	block := "-- >>> AgenC keybindings (agenc rex uninject removes this) >>>\nrequire(\"agenc\")\n-- <<< AgenC keybindings <<<\n"
	if err := os.WriteFile(initPath, []byte(block), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, backend := range []string{"tmux", ""} {
		if got := rexUninjectAdvice(agencDirpath, backend); !strings.Contains(got, "agenc rex uninject") {
			t.Errorf("backend %q installed: advice %q", backend, got)
		}
	}
	if got := rexUninjectAdvice(agencDirpath, "rex"); got != "" {
		t.Errorf("advice when staying on rex: %q", got)
	}
}

// TestRexInjectAndUninjectFailuresArePlain checks a refusal prints one plain
// line on stderr (no Go frames), and still returns an error so the exit is 1.
func TestRexInjectAndUninjectFailuresArePlain(t *testing.T) {
	restoreSilenceErrors(t)
	tmp := t.TempDir()
	t.Setenv("PATH", tmp)
	t.Setenv(config.TestEnvVar, "")
	t.Setenv("AGENC_DIRPATH", filepath.Join(tmp, "agenc"))
	writeTerminalBackend(t, filepath.Join(tmp, "agenc"), "tmux")

	// uninject refuses a symlinked init.lua that holds the block.
	realPath := filepath.Join(tmp, "real", "init.lua")
	if _, err := rex.Install(realPath, "-- AgenC keybindings for Rex\n-- Generated by: agenc rex inject. test\n"); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(tmp, "link", "init.lua")
	if err := os.MkdirAll(filepath.Dir(linkPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realPath, linkPath); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name   string
		cmd    *cobra.Command
		run    func(*cobra.Command, []string) error
		config string
		want   string
	}{
		{"inject", rexInjectCmd, runRexInject, realPath, `terminalBackend is "tmux"`},
		{"uninject", rexUninjectCmd, runRexUninject, linkPath, "is a symlink"},
	}
	for _, c := range cases {
		t.Setenv("REX_CONFIG", c.config)
		var stderr bytes.Buffer
		c.cmd.SetErr(&stderr)
		err := c.run(c.cmd, nil)
		c.cmd.SetErr(nil)
		if err == nil {
			t.Fatalf("%s: expected a refusal", c.name)
		}
		got := stderr.String()
		if !strings.Contains(got, c.want) {
			t.Errorf("%s: stderr %q lacks %q", c.name, got, c.want)
		}
		if strings.Contains(got, ".go:") || strings.Contains(got, "--- at") {
			t.Errorf("%s: stderr has Go frames: %q", c.name, got)
		}
	}
}

// TestRexUsageErrorsStillPrint checks flag errors, which happen before RunE,
// keep cobra's output.
func TestRexUsageErrorsStillPrint(t *testing.T) {
	var stderr bytes.Buffer
	rootCmd.SetErr(&stderr)
	rootCmd.SetOut(&bytes.Buffer{})
	rootCmd.SetArgs([]string{"rex", "inject", "--bogus"})
	t.Cleanup(func() {
		rootCmd.SetErr(nil)
		rootCmd.SetOut(nil)
		rootCmd.SetArgs(nil)
	})
	if err := rootCmd.Execute(); err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(stderr.String(), "unknown flag") {
		t.Errorf("stderr %q lacks the flag error (root %v inject %v)", stderr.String(), rootCmd.SilenceErrors, rexInjectCmd.SilenceErrors)
	}
}

// TestReportRexFailureKeepsContextOnOneLine checks inject and uninject print
// the whole message chain, without Go frames, on one line.
func TestReportRexFailureKeepsContextOnOneLine(t *testing.T) {
	root := stacktrace.NewError("rename /x/init.lua: permission denied")
	err := stacktrace.Propagate(stacktrace.Propagate(root, "restoring the previous files failed"), "rex config check failed")
	var stderr bytes.Buffer
	c := &cobra.Command{}
	c.SetErr(&stderr)
	if got := reportRexFailure(c, err); got == nil {
		t.Fatal("reportRexFailure swallowed the error")
	}
	out := stderr.String()
	for _, want := range []string{"rex config check failed", "restoring the previous files failed", "permission denied"} {
		if !strings.Contains(out, want) {
			t.Errorf("stderr %q lacks %q", out, want)
		}
	}
	if strings.Contains(out, ".go:") || strings.Contains(out, "--- at") || strings.Count(out, "\n") != 1 {
		t.Errorf("stderr is not one plain line: %q", out)
	}
}
