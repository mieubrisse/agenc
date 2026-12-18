package server

import (
	"bytes"
	"context"
	"log"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/odyssey/agenc/internal/config"
)

func TestWaitForShellPATH_NilChannelReturns(t *testing.T) {
	s := &Server{}
	done := make(chan struct{})
	go func() {
		s.waitForShellPATH()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("waitForShellPATH blocked on a nil channel")
	}
}

func TestWaitForShellPATH_BlocksUntilClosed(t *testing.T) {
	s := &Server{shellPATHReady: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		s.waitForShellPATH()
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("waitForShellPATH returned before the channel was closed")
	case <-time.After(100 * time.Millisecond):
	}
	close(s.shellPATHReady)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("waitForShellPATH did not return after the channel was closed")
	}
}

// newShellPathTestServer returns a Server over a temp agenc dir whose
// config.yml holds configYAML, and the buffer its logger writes to.
func newShellPathTestServer(t *testing.T, configYAML string) (*Server, *bytes.Buffer) {
	t.Helper()
	dir := t.TempDir()
	cfgPath := config.GetConfigFilepath(dir)
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte(configYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	return &Server{
		agencDirpath: dir,
		logger:       log.New(&buf, "", 0),
		cronSyncer:   newCronSyncerWithManager(dir, newMockManager()),
	}, &buf
}

func waitReady(t *testing.T, s *Server, within time.Duration) {
	t.Helper()
	select {
	case <-s.shellPATHReady:
	case <-time.After(within):
		t.Fatalf("shell PATH resolution did not finish within %v", within)
	}
}

func TestStartShellPATHResolution_OffClosesImmediately(t *testing.T) {
	t.Setenv("PATH", "/usr/bin:/bin")
	s, buf := newShellPathTestServer(t, "shellPathMode: off\n")
	s.startShellPATHResolution(context.Background())
	waitReady(t, s, 100*time.Millisecond)
	if got := os.Getenv("PATH"); got != "/usr/bin:/bin" {
		t.Errorf("PATH changed with mode off: %q", got)
	}
	if got := s.cronSyncer.plistPATHValue(); got != "" {
		t.Errorf("plist PATH set with mode off: %q", got)
	}
	assertOneShellPATHLine(t, buf.String(), "Shell PATH: mode=off; keeping inherited PATH")
}

// assertOneShellPATHLine checks the log holds exactly one "Shell PATH:" line,
// that it contains want, and that it carries no ANSI escape.
func assertOneShellPATHLine(t *testing.T, logged, want string) {
	t.Helper()
	var lines []string
	for _, l := range strings.Split(logged, "\n") {
		if strings.Contains(l, "Shell PATH:") {
			lines = append(lines, l)
		}
	}
	if len(lines) != 1 {
		t.Fatalf("expected exactly one Shell PATH line, got %d: %q", len(lines), logged)
	}
	if !strings.Contains(lines[0], want) {
		t.Errorf("Shell PATH line %q lacks %q", lines[0], want)
	}
	if strings.Contains(lines[0], "\x1b") {
		t.Errorf("Shell PATH line carries ANSI: %q", lines[0])
	}
}

func TestStartShellPATHResolution_InvalidModeTreatedAsOff(t *testing.T) {
	t.Setenv("PATH", "/usr/bin:/bin")
	s, buf := newShellPathTestServer(t, "shellPathMode: bogus\n")
	s.startShellPATHResolution(context.Background())
	waitReady(t, s, 100*time.Millisecond)
	if got := os.Getenv("PATH"); got != "/usr/bin:/bin" {
		t.Errorf("PATH changed with an invalid mode: %q", got)
	}
	assertOneShellPATHLine(t, buf.String(), "keeping inherited PATH")
}

func TestStartShellPATHResolution_AdoptsStandInShell(t *testing.T) {
	shellDir := t.TempDir()
	shell := filepath.Join(shellDir, "standin-shell")
	body := "#!/bin/sh\n/bin/echo noise\n/bin/echo __AGENC_PATH_BEGIN__\n/bin/echo /e2e/bin:/usr/bin\n/bin/echo __AGENC_PATH_END__\n"
	if err := os.WriteFile(shell, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	t.Setenv("PATH", "/usr/bin:/bin")

	s, buf := newShellPathTestServer(t, "shellPathMode: login\n")
	s.startShellPATHResolution(context.Background())
	waitReady(t, s, 15*time.Second)

	if got, want := os.Getenv("PATH"), "/e2e/bin:/usr/bin:/bin"; got != want {
		t.Errorf("PATH = %q, want %q", got, want)
	}
	if got, want := s.cronSyncer.plistPATHValue(), "/e2e/bin:/usr/bin"; got != want {
		t.Errorf("plist PATH = %q, want %q", got, want)
	}
	logged := buf.String()
	for _, want := range []string{"mode=login", "shell=" + shell, "PATH=/e2e/bin:/usr/bin:/bin", "shellPathMode: off"} {
		if !strings.Contains(logged, want) {
			t.Errorf("log %q lacks %q", logged, want)
		}
	}
	if strings.Contains(logged, "noise") || strings.Contains(logged, "\x1b") {
		t.Errorf("log carries shell output or ANSI: %q", logged)
	}
}

// The shell must not see the server's inherited PATH: login shells keep
// inherited entries (macOS path_helper appends them), so they would flow into
// the plists and, through a cron-forked server, back again for ever.
func TestStartShellPATHResolution_ShellGetsCleanPATHAndRunsInHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	wantHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatal(err)
	}
	shellDir := t.TempDir()
	cwdFile := filepath.Join(shellDir, "cwd")
	shell := filepath.Join(shellDir, "echo-path-shell")
	// Prints the PATH it received, plus one entry of its own, and records its
	// working directory.
	body := "#!/bin/sh\n/bin/pwd -P > " + cwdFile + "\n/bin/echo __AGENC_PATH_BEGIN__\n/bin/echo \"/shell/bin:$PATH\"\n/bin/echo __AGENC_PATH_END__\n"
	if err := os.WriteFile(shell, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	t.Setenv("PATH", "/stale/entry:/usr/bin:/bin")

	s, _ := newShellPathTestServer(t, "shellPathMode: login\n")
	s.startShellPATHResolution(context.Background())
	waitReady(t, s, 15*time.Second)

	plist := s.cronSyncer.plistPATHValue()
	if want := "/shell/bin:/usr/bin:/bin:/usr/sbin:/sbin"; plist != want {
		t.Errorf("plist PATH = %q, want %q", plist, want)
	}
	if strings.Contains(plist, "/stale/entry") {
		t.Errorf("plist PATH carries the inherited entry: %q", plist)
	}
	if got := os.Getenv("PATH"); !strings.Contains(got, "/stale/entry") || !strings.HasPrefix(got, "/shell/bin:") {
		t.Errorf("server PATH = %q, want the shell's entries then /stale/entry", got)
	}
	cwd, err := os.ReadFile(cwdFile)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(cwd)); got != wantHome {
		t.Errorf("shell ran in %q, want HOME %q", got, wantHome)
	}
}

func TestStartShellPATHResolution_FailureKeepsInheritedPATH(t *testing.T) {
	shellDir := t.TempDir()
	shell := filepath.Join(shellDir, "failing-shell")
	if err := os.WriteFile(shell, []byte("#!/bin/sh\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	t.Setenv("PATH", "/usr/bin:/bin")

	s, buf := newShellPathTestServer(t, "shellPathMode: login\n")
	s.startShellPATHResolution(context.Background())
	waitReady(t, s, 15*time.Second)

	if got := os.Getenv("PATH"); got != "/usr/bin:/bin" {
		t.Errorf("PATH changed after a failed resolution: %q", got)
	}
	if got := s.cronSyncer.plistPATHValue(); got != "" {
		t.Errorf("plist PATH set after a failed resolution: %q", got)
	}
	if !strings.Contains(buf.String(), "keeping inherited PATH") {
		t.Errorf("expected failure log, got %q", buf.String())
	}
}

// TestCronMutation_DoesNotHoldConfigLockWhileWaitingForShellPATH guards
// against a cron handler waiting for shell PATH resolution while it holds the
// cross-process config lock, which has no timeout: every other holder (repo
// and sleep handlers, CLI config commands) would block behind it.
func TestCronMutation_DoesNotHoldConfigLockWhileWaitingForShellPATH(t *testing.T) {
	t.Setenv(config.TestEnvVar, "1") // the cron sync must not touch launchd
	s, _ := newShellPathTestServer(t, "")
	s.shellPATHReady = make(chan struct{})

	body := `{"name":"nightly","schedule":"0 9 * * *","prompt":"hello"}`
	req := httptest.NewRequest("POST", "/crons", strings.NewReader(body))
	w := httptest.NewRecorder()
	handlerDone := make(chan error, 1)
	go func() { handlerDone <- s.handleCreateCron(w, req) }()

	// Give the handler time to reach its wait.
	time.Sleep(100 * time.Millisecond)
	select {
	case err := <-handlerDone:
		t.Fatalf("handler finished before shell PATH was ready: %v", err)
	default:
	}

	lockTaken := make(chan func(), 1)
	go func() {
		release, err := config.AcquireConfigLock(s.agencDirpath)
		if err != nil {
			t.Errorf("AcquireConfigLock: %v", err)
			lockTaken <- func() {}
			return
		}
		lockTaken <- release
	}()
	select {
	case release := <-lockTaken:
		release()
	case <-time.After(2 * time.Second):
		close(s.shellPATHReady)
		if release := <-lockTaken; release != nil {
			release()
		}
		<-handlerDone
		t.Fatal("config lock was held while the cron handler waited for shell PATH")
	}

	close(s.shellPATHReady)
	select {
	case err := <-handlerDone:
		if err != nil {
			t.Fatalf("handler: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("handler did not finish after shell PATH was ready")
	}
	if w.Code != 201 {
		t.Errorf("status = %d, want 201", w.Code)
	}
}

// The start-up log line reports claude as the resolver finds it, naming the
// source, so it agrees with what a spawn will run.
func TestStartShellPATHResolution_LogsClaudeFromResolver(t *testing.T) {
	shellDir := t.TempDir()
	shell := filepath.Join(shellDir, "standin-shell")
	body := "#!/bin/sh\n/bin/echo __AGENC_PATH_BEGIN__\n/bin/echo /usr/bin\n/bin/echo __AGENC_PATH_END__\n"
	if err := os.WriteFile(shell, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	claude := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(claude, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("AGENC_CLAUDE_BIN", "")

	s, buf := newShellPathTestServer(t, "shellPathMode: login\nclaudeBinary: "+claude+"\n")
	s.startShellPATHResolution(context.Background())
	waitReady(t, s, 15*time.Second)

	if want := "claude=" + claude + " (from config)"; !strings.Contains(buf.String(), want) {
		t.Errorf("log %q lacks %q", buf.String(), want)
	}
}

// A config that fails to load must not be silently skipped: resolving without
// it could report a claude other than the one config names.
func TestStartShellPATHResolution_LogsUnreadableConfig(t *testing.T) {
	shellDir := t.TempDir()
	shell := filepath.Join(shellDir, "standin-shell")
	body := "#!/bin/sh\n/bin/echo __AGENC_PATH_BEGIN__\n/bin/echo /usr/bin\n/bin/echo __AGENC_PATH_END__\n"
	if err := os.WriteFile(shell, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("AGENC_CLAUDE_BIN", "")

	// shellPathMode parses on its own, but the retired defaultModel key makes
	// the full config load fail.
	s, buf := newShellPathTestServer(t, "shellPathMode: login\ndefaultModel: opus\n")
	s.startShellPATHResolution(context.Background())
	waitReady(t, s, 15*time.Second)

	if want := "claude=unresolved: config unreadable: "; !strings.Contains(buf.String(), want) {
		t.Errorf("log %q lacks %q", buf.String(), want)
	}
}
