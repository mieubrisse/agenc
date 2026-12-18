package cmd

import (
	"bytes"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/server"
)

// TestCheckNoClaudeModificationsOverlay_Absent verifies that the check passes
// cleanly when the retired claude-modifications directory does not exist.
func TestCheckNoClaudeModificationsOverlay_Absent(t *testing.T) {
	agencDirpath := t.TempDir()
	t.Setenv("AGENC_DIRPATH", agencDirpath)

	result := checkNoClaudeModificationsOverlay()
	if !result.passed {
		t.Errorf("expected check to pass when overlay directory absent, got: %s", result.message)
	}
}

// TestCheckNoClaudeModificationsOverlay_Present verifies that the check warns
// when the retired claude-modifications directory exists in the config dir.
func TestCheckNoClaudeModificationsOverlay_Present(t *testing.T) {
	agencDirpath := t.TempDir()
	t.Setenv("AGENC_DIRPATH", agencDirpath)

	// Create the retired overlay directory
	overlayDirpath := filepath.Join(config.GetConfigDirpath(agencDirpath), claudeModificationsDirname)
	if err := os.MkdirAll(overlayDirpath, 0755); err != nil {
		t.Fatalf("failed to create overlay directory: %v", err)
	}

	result := checkNoClaudeModificationsOverlay()
	if result.passed {
		t.Error("expected check to fail when overlay directory exists, but it passed")
	}
	if result.message == "" {
		t.Error("expected a non-empty warning message, got empty string")
	}
}

func healthyDoctorResponse(serverVersion string) *server.DoctorResponse {
	return &server.DoctorResponse{
		ServerVersion: serverVersion,
		ShellPathMode: "interactive",
		PathSource:    "shell: adopted from /bin/zsh (interactive mode)",
		Path:          "/opt/homebrew/bin:/usr/bin:/bin",
		Claude: server.DoctorClaude{
			Path:    "/opt/homebrew/bin/claude",
			Source:  "PATH",
			Version: "2.1.0 (Claude Code)",
		},
		Checks: []server.DoctorCheck{
			{Name: "claude resolves", OK: true, Detail: "/opt/homebrew/bin/claude (from PATH)"},
			{Name: "claude --version", OK: true, Detail: "2.1.0 (Claude Code)"},
		},
	}
}

func TestRenderDoctorReportPrintsEverySectionWithoutANSI(t *testing.T) {
	var buf bytes.Buffer
	failed := renderDoctorReport(&buf, "1.2.3", doctorServerState{report: healthyDoctorResponse("1.2.3")}, doctorLocalView{})
	out := buf.String()
	if failed {
		t.Errorf("a healthy report failed:\n%s", out)
	}
	for _, want := range []string{
		"AgenC CLI", "1.2.3",
		"AgenC server", "shellPathMode: interactive", "PATH source: shell: adopted from /bin/zsh",
		"PATH\n  /opt/homebrew/bin\n  /usr/bin\n  /bin\n",
		"claude", "/opt/homebrew/bin/claude", "source: PATH", "2.1.0 (Claude Code)",
		"OK  claude resolves", "OK  claude --version", "OK  server version matches CLI",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("report lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "\x1b") {
		t.Errorf("report carries an ANSI escape: %q", out)
	}
}

func TestRenderDoctorReportFlagsAVersionMismatch(t *testing.T) {
	var buf bytes.Buffer
	failed := renderDoctorReport(&buf, "1.2.3", doctorServerState{report: healthyDoctorResponse("1.0.0")}, doctorLocalView{})
	out := buf.String()
	if !failed {
		t.Errorf("a version mismatch did not fail:\n%s", out)
	}
	if !strings.Contains(out, "--  server version matches CLI") || !strings.Contains(out, "1.0.0") {
		t.Errorf("mismatch not flagged:\n%s", out)
	}
}

func TestRenderDoctorReportFailsOnAFailedCheck(t *testing.T) {
	resp := healthyDoctorResponse("1.2.3")
	resp.Claude = server.DoctorClaude{Error: "claudeBinary in config.yml is \"/nonexistent\": no such file\nfix it"}
	resp.Checks = []server.DoctorCheck{{Name: "claude resolves", OK: false, Detail: "claudeBinary in config.yml is \"/nonexistent\": no such file"}}
	var buf bytes.Buffer
	failed := renderDoctorReport(&buf, "1.2.3", doctorServerState{report: resp}, doctorLocalView{})
	out := buf.String()
	if !failed {
		t.Errorf("a failed check did not fail the report:\n%s", out)
	}
	if !strings.Contains(out, `--  claude resolves: claudeBinary in config.yml is "/nonexistent"`) {
		t.Errorf("failed check not shown:\n%s", out)
	}
	if !strings.Contains(out, "fix it") {
		t.Errorf("the full claude error is not shown:\n%s", out)
	}
}

func TestRenderDoctorReportWithTheServerDown(t *testing.T) {
	local := doctorLocalView{
		Path:   "/shell/bin:/usr/bin",
		Claude: server.DoctorClaude{Path: "/shell/bin/claude", Source: "PATH"},
	}
	var buf bytes.Buffer
	failed := renderDoctorReport(&buf, "1.2.3", doctorServerState{err: errors.New("the AgenC server is not running")}, local)
	out := buf.String()
	if !failed {
		t.Errorf("an unreachable server did not fail:\n%s", out)
	}
	for _, want := range []string{"not reachable", "the AgenC server is not running", "PATH (this shell)\n  /shell/bin\n  /usr/bin\n", "path: /shell/bin/claude", "--  server reachable"} {
		if !strings.Contains(out, want) {
			t.Errorf("report lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "\x1b") {
		t.Errorf("report carries an ANSI escape: %q", out)
	}
}

func TestRunDoctorReturnsAnErrorWhenTheServerIsDown(t *testing.T) {
	agencDirpath := t.TempDir()
	t.Setenv("AGENC_DIRPATH", agencDirpath)
	if err := runDoctor(doctorCmd, nil); err == nil {
		t.Error("runDoctor returned nil with no server running")
	}
}

// checkLines returns the lines of the Checks section, up to the blank line
// that ends it.
func checkLines(t *testing.T, out string) []string {
	t.Helper()
	_, after, ok := strings.Cut(out, "Checks\n")
	if !ok {
		t.Fatalf("no Checks section:\n%s", out)
	}
	section, _, _ := strings.Cut(after, "\n\n")
	return strings.Split(strings.TrimRight(section, "\n"), "\n")
}

func TestRenderDoctorReportWithAnOutdatedServer(t *testing.T) {
	local := doctorLocalView{Path: "/shell/bin", Claude: server.DoctorClaude{Path: "/shell/bin/claude", Source: "PATH"}}
	state := doctorServerState{
		health: &server.HealthResponse{Status: "ok", Version: "1.0.0"},
		err:    errors.New("server returned status 404"),
	}
	var buf bytes.Buffer
	failed := renderDoctorReport(&buf, "1.2.3", state, local)
	out := buf.String()
	if !failed {
		t.Errorf("an outdated server did not fail:\n%s", out)
	}
	for _, want := range []string{
		"  version: 1.0.0  (differs from the CLI's 1.2.3)",
		"--  server version matches CLI: ",
		"agenc server restart",
		"claude (as this shell resolves it)",
		"path: /shell/bin/claude",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("report lacks %q:\n%s", want, out)
		}
	}
	for _, unwanted := range []string{"not reachable", "agenc server start"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("an outdated but running server is reported with %q:\n%s", unwanted, out)
		}
	}
}

// A server that matches the CLI's version yet has no /doctor (a dev build
// whose version string did not change) still fails, and still says restart.
func TestRenderDoctorReportWithASameVersionServerLackingDoctor(t *testing.T) {
	state := doctorServerState{health: &server.HealthResponse{Version: "1.2.3"}, err: errors.New("404")}
	var buf bytes.Buffer
	failed := renderDoctorReport(&buf, "1.2.3", state, doctorLocalView{})
	out := buf.String()
	if !failed || !strings.Contains(out, "--  server version matches CLI: ") || !strings.Contains(out, "agenc server restart") {
		t.Errorf("failed=%v, want a failed version check naming restart:\n%s", failed, out)
	}
}

func TestRenderDoctorReportKeepsOneLinePerCheck(t *testing.T) {
	resp := healthyDoctorResponse("1.2.3")
	resp.Checks = []server.DoctorCheck{{Name: "claude resolves", Detail: "first line\nsecond line\n --- at stack frame"}}
	for name, state := range map[string]doctorServerState{
		"server check": {report: resp},
		"unreachable":  {err: errors.New("did not answer: dial failed\n --- at client.go:47")},
	} {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			renderDoctorReport(&buf, "1.2.3", state, doctorLocalView{Claude: server.DoctorClaude{Error: "not found\nPATH searched: x"}})
			out := buf.String()
			for _, line := range checkLines(t, out) {
				if !strings.HasPrefix(line, "  OK  ") && !strings.HasPrefix(line, "  --  ") {
					t.Errorf("Checks section has a continuation line %q:\n%s", line, out)
				}
			}
			if strings.Contains(out, "--- at") && name == "unreachable" {
				t.Errorf("a stack trace reached the output:\n%s", out)
			}
		})
	}
}

func TestQueryDoctorFallsBackToHealthOnA404(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "agdoc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "s.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok","version":"0.9.0"}`))
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	state := queryDoctor(server.NewClient(socket))
	if state.report != nil {
		t.Fatalf("got a report from a server with no /doctor: %+v", state.report)
	}
	if state.health == nil || state.health.Version != "0.9.0" {
		t.Fatalf("health = %+v, want version 0.9.0", state.health)
	}
	if state.err == nil || strings.Contains(state.err.Error(), "\n") {
		t.Errorf("err = %q, want one line", state.err)
	}
}
