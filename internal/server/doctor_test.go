package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/odyssey/agenc/internal/claudebin"
	"github.com/odyssey/agenc/internal/version"
)

// writeStandInClaude writes an executable shell script named claude whose body
// is body, and returns its path.
func writeStandInClaude(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// doctorTestServer is a server over a temp agenc dir whose config.yml holds
// configYAML, with the real claude resolver and no AGENC_CLAUDE_BIN.
func doctorTestServer(t *testing.T, configYAML string) *Server {
	t.Helper()
	useRealClaudeResolver(t)
	t.Setenv(claudebin.EnvVar, "")
	s, _ := newShellPathTestServer(t, configYAML)
	return s
}

func runDoctor(t *testing.T, s *Server) DoctorResponse {
	t.Helper()
	rec := httptest.NewRecorder()
	if err := s.handleDoctor(rec, httptest.NewRequest("GET", "/doctor", nil)); err != nil {
		t.Fatalf("handleDoctor: %v", err)
	}
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var resp DoctorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return resp
}

func findCheck(t *testing.T, resp DoctorResponse, name string) DoctorCheck {
	t.Helper()
	for _, c := range resp.Checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no check named %q in %+v", name, resp.Checks)
	return DoctorCheck{}
}

func TestHandleDoctorReportsEveryField(t *testing.T) {
	claude := writeStandInClaude(t, "echo '9.9.9 (Claude Code)'\n")
	s := doctorTestServer(t, "claudeBinary: "+claude+"\nshellPathMode: off\n")
	t.Setenv("PATH", "/doctor/test/bin:/usr/bin:/bin")
	s.startShellPATHResolution(context.Background())

	resp := runDoctor(t, s)

	if resp.ServerVersion != version.Version {
		t.Errorf("server_version = %q, want %q", resp.ServerVersion, version.Version)
	}
	if resp.ShellPathMode != "off" {
		t.Errorf("shell_path_mode = %q, want off", resp.ShellPathMode)
	}
	if !strings.Contains(resp.PathSource, "inherited") || !strings.Contains(resp.PathSource, "shellPathMode is off") {
		t.Errorf("path_source = %q, want it to say the PATH is inherited because shellPathMode is off", resp.PathSource)
	}
	if resp.Path != "/doctor/test/bin:/usr/bin:/bin" {
		t.Errorf("path = %q, want the server's PATH", resp.Path)
	}
	if resp.Claude.Path != claude || resp.Claude.Source != claudebin.SourceConfig {
		t.Errorf("claude = %+v, want path %q from config", resp.Claude, claude)
	}
	if resp.Claude.Version != "9.9.9 (Claude Code)" || resp.Claude.Error != "" {
		t.Errorf("claude version/error = %q/%q", resp.Claude.Version, resp.Claude.Error)
	}
	if len(resp.Checks) == 0 {
		t.Fatal("no checks")
	}
	for _, c := range resp.Checks {
		if !c.OK {
			t.Errorf("check %q failed: %s", c.Name, c.Detail)
		}
	}
	if d := findCheck(t, resp, doctorCheckClaudeResolves).Detail; !strings.Contains(d, claude) {
		t.Errorf("resolve detail %q lacks the path", d)
	}
	if d := findCheck(t, resp, doctorCheckClaudeRuns).Detail; !strings.Contains(d, "9.9.9") {
		t.Errorf("version detail %q lacks the version", d)
	}
}

func TestHandleDoctorNamesAMissingOverride(t *testing.T) {
	s := doctorTestServer(t, "claudeBinary: /nonexistent/claude\n")
	resp := runDoctor(t, s)

	if !strings.Contains(resp.Claude.Error, `claudeBinary in config.yml is "/nonexistent/claude"`) {
		t.Errorf("claude.error %q does not name the override", resp.Claude.Error)
	}
	c := findCheck(t, resp, doctorCheckClaudeResolves)
	if c.OK || !strings.Contains(c.Detail, "claudeBinary") {
		t.Errorf("resolve check = %+v, want a failure naming claudeBinary", c)
	}
	if resp.Claude.Path != "" || resp.Claude.Version != "" {
		t.Errorf("claude = %+v, want no path or version", resp.Claude)
	}
}

func TestHandleDoctorReportsAClaudeThatWillNotRun(t *testing.T) {
	claude := writeStandInClaude(t, "echo 'broken install' >&2\nexit 2\n")
	s := doctorTestServer(t, "claudeBinary: "+claude+"\n")
	resp := runDoctor(t, s)

	if resp.Claude.Path != claude {
		t.Errorf("claude.path = %q, want %q", resp.Claude.Path, claude)
	}
	c := findCheck(t, resp, doctorCheckClaudeRuns)
	if c.OK || !strings.Contains(c.Detail, "broken install") {
		t.Errorf("version check = %+v, want a failure carrying stderr", c)
	}
	if !strings.Contains(resp.Claude.Error, "broken install") {
		t.Errorf("claude.error = %q, want the stderr", resp.Claude.Error)
	}
	if !findCheck(t, resp, doctorCheckClaudeResolves).OK {
		t.Error("resolve check failed, but claude did resolve")
	}
}

func TestHandleDoctorTimesOutAHangingClaude(t *testing.T) {
	old := claudeVersionTimeout
	claudeVersionTimeout = 200 * time.Millisecond
	t.Cleanup(func() { claudeVersionTimeout = old })

	claude := writeStandInClaude(t, "sleep 30\n")
	s := doctorTestServer(t, "claudeBinary: "+claude+"\n")

	start := time.Now()
	resp := runDoctor(t, s)
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("doctor took %v with a hanging claude", took)
	}
	c := findCheck(t, resp, doctorCheckClaudeRuns)
	if c.OK || !strings.Contains(c.Detail, "timed out") {
		t.Errorf("version check = %+v, want a time-out failure", c)
	}
}

func TestClaudeVersionTimeoutIsFiveSeconds(t *testing.T) {
	if claudeVersionTimeout != 5*time.Second {
		t.Errorf("claudeVersionTimeout = %v, want 5s", claudeVersionTimeout)
	}
}

func TestHandleDoctorReportsAnUnreadableConfig(t *testing.T) {
	// defaultModel is retired, so the full config load fails.
	s := doctorTestServer(t, "defaultModel: opus\n")
	resp := runDoctor(t, s)
	c := findCheck(t, resp, doctorCheckClaudeResolves)
	if c.OK || !strings.Contains(c.Detail, "config.yml") {
		t.Errorf("resolve check = %+v, want a failure naming config.yml", c)
	}
}

func TestHandleDoctorBeforeShellPATHResolutionRan(t *testing.T) {
	claude := writeStandInClaude(t, "echo 1.0.0\n")
	s := doctorTestServer(t, "claudeBinary: "+claude+"\n")
	resp := runDoctor(t, s)
	if resp.ShellPathMode != "unknown" {
		t.Errorf("shell_path_mode = %q, want unknown", resp.ShellPathMode)
	}
	if resp.PathSource != "unknown: shell PATH resolution has not run" {
		t.Errorf("path_source = %q, want the unknown source", resp.PathSource)
	}
}

func TestShellPATHStatusRecordsAdoptedShell(t *testing.T) {
	shellDir := t.TempDir()
	shell := filepath.Join(shellDir, "standin-shell")
	body := "#!/bin/sh\n/bin/echo __AGENC_PATH_BEGIN__\n/bin/echo /e2e/bin:/usr/bin\n/bin/echo __AGENC_PATH_END__\n"
	if err := os.WriteFile(shell, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	t.Setenv("PATH", "/usr/bin:/bin")

	s, _ := newShellPathTestServer(t, "shellPathMode: login\n")
	s.startShellPATHResolution(context.Background())
	waitReady(t, s, 15*time.Second)

	mode, source := s.shellPATHReport()
	if mode != "login" {
		t.Errorf("mode = %q, want login", mode)
	}
	if !strings.Contains(source, "shell") || !strings.Contains(source, shell) {
		t.Errorf("source = %q, want it to name the adopted shell", source)
	}
}

func TestShellPATHStatusRecordsAFailedShell(t *testing.T) {
	shellDir := t.TempDir()
	shell := filepath.Join(shellDir, "failing-shell")
	if err := os.WriteFile(shell, []byte("#!/bin/sh\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	t.Setenv("PATH", "/usr/bin:/bin")

	s, _ := newShellPathTestServer(t, "shellPathMode: login\n")
	s.startShellPATHResolution(context.Background())
	waitReady(t, s, 15*time.Second)

	mode, source := s.shellPATHReport()
	if mode != "login" || !strings.HasPrefix(source, "inherited") {
		t.Errorf("mode/source = %q/%q, want login and an inherited source", mode, source)
	}
}

func TestShellPATHStatusRecordsAnInvalidMode(t *testing.T) {
	s, _ := newShellPathTestServer(t, "shellPathMode: bogus\n")
	s.startShellPATHResolution(context.Background())
	waitReady(t, s, time.Second)
	mode, source := s.shellPATHReport()
	if mode != "off" || !strings.Contains(source, `"bogus"`) {
		t.Errorf("mode/source = %q/%q, want off and a source naming the invalid value", mode, source)
	}
}
