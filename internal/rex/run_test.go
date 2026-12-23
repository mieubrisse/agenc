package rex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// hangScript leaves a grandchild holding stdout open after rex itself is
// killed (CommandContext sends SIGKILL), which only WaitDelay can cut off.
// The sleeps outlast the 200ms deadline plus the 2s WaitDelay.
const hangScript = "sleep 10 & sleep 10"

const (
	hangTimeout = 200 * time.Millisecond
	slowTimeout = 10 * time.Second
)

// installFakeRexBinary puts an executable `rex` shell script first on PATH and
// sets the deadline to timeout. Callers must not be parallel: this mutates PATH and package state.
func installFakeRexBinary(t *testing.T, script string, timeout time.Duration) {
	t.Helper()
	dir := t.TempDir()
	body := "#!/bin/sh\n" + script + "\n"
	if err := os.WriteFile(filepath.Join(dir, "rex"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	old := rexCallTimeout
	rexCallTimeout = timeout
	t.Cleanup(func() { rexCallTimeout = old })
}

func assertTimedOut(t *testing.T, err error, elapsed time.Duration, wantArgs string) {
	t.Helper()
	if elapsed >= 5*time.Second {
		t.Errorf("call took %s, want under 5s", elapsed)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
	if !strings.Contains(err.Error(), wantArgs) {
		t.Errorf("err %q does not contain %q", err, wantArgs)
	}
	if !strings.Contains(err.Error(), "did not finish within 200ms") {
		t.Errorf("err %q does not name the deadline", err)
	}
}

func TestRunRexTimesOutAndNamesTheCall(t *testing.T) {
	installFakeRexBinary(t, hangScript, hangTimeout)
	start := time.Now()
	_, err := runRex(nil, "--autostart=false", "send", "-b", "block:abc", "--", "x")
	assertTimedOut(t, err, time.Since(start), "send -b block:abc")
}

func TestRunRexStdinTimesOut(t *testing.T) {
	installFakeRexBinary(t, hangScript, hangTimeout)
	start := time.Now()
	_, err := runRex([]byte("hi"), "api", "call", "-s", "block:def", "session.new_layer", "-")
	assertTimedOut(t, err, time.Since(start), "block:def")
}

func TestRunRexNonZeroExitKeepsStderr(t *testing.T) {
	installFakeRexBinary(t, "echo boom >&2; exit 1", slowTimeout)
	_, err := runRex(nil, "x")
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v, want it to contain stderr", err)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("non-zero exit must not read as a timeout: %v", err)
	}
}

func TestRunRexSuccessReturnsStdout(t *testing.T) {
	installFakeRexBinary(t, "cat; echo out", slowTimeout)
	out, err := runRex([]byte("in\n"), "x")
	if err != nil || string(out) != "in\nout\n" {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

// The rex CLI looks blocks up only in the session of REX_BLOCK or REX_SESSION,
// so a server started from a tab must not pass either on.
func TestBackendCallsDoNotCarryTheStartingTab(t *testing.T) {
	installFakeRexBinary(t, `echo "block=$REX_BLOCK session=$REX_SESSION server=$REX_SERVER"`, slowTimeout)
	t.Setenv("REX_BLOCK", "block:elsewhere")
	t.Setenv("REX_SESSION", "session:elsewhere")
	t.Setenv("REX_SERVER", "unix:///private")

	const inherited = "block=block:elsewhere session=session:elsewhere server=unix:///private\n"
	if out, err := NewRunner().run(nil, "x"); err != nil || string(out) != inherited {
		t.Fatalf("control: Runner call saw %q (err %v), want the caller's tab %q", out, err, inherited)
	}

	const want = "block= session= server=unix:///private\n"
	b := NewBackend("pool", "", nil)
	if out, err := b.run("x"); err != nil || string(out) != want {
		t.Errorf("Backend.run saw %q (err %v), want %q", out, err, want)
	}
	if out, err := b.runStdin([]byte("p"), "x"); err != nil || string(out) != want {
		t.Errorf("Backend.runStdin saw %q (err %v), want %q", out, err, want)
	}
}

func TestConstructorsUseTheDeadline(t *testing.T) {
	installFakeRexBinary(t, hangScript, hangTimeout)
	calls := map[string]func() error{
		"Backend.run": func() error {
			_, err := NewBackend("pool", "", nil).run("block", "inspect", "block:x")
			return err
		},
		"Backend.runStdin": func() error {
			_, err := NewBackend("pool", "", nil).runStdin([]byte("p"), "send", "-b", "block:x")
			return err
		},
		"Runner.run": func() error {
			_, err := NewRunner().run(nil, "block", "inspect", "block:x")
			return err
		},
		"ConfigTool.Run": func() error {
			_, err := NewConfigTool().Run("config", "reload")
			return err
		},
	}
	for name, call := range calls {
		start := time.Now()
		err := call()
		if time.Since(start) >= 5*time.Second {
			t.Errorf("%s took %s, want under 5s", name, time.Since(start))
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s err = %v, want context.DeadlineExceeded", name, err)
		}
	}
}

func TestNoDirectRexExec(t *testing.T) {
	direct := regexp.MustCompile(`exec\.Command(Context)?\([^)]*"rex"`)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	scanned, sawRunGo := 0, false
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		scanned++
		if f == "run.go" {
			sawRunGo = direct.Match(data)
			continue
		}
		for i, line := range strings.Split(string(data), "\n") {
			if direct.MatchString(line) {
				t.Errorf("%s:%d execs rex directly; use runRex: %s", f, i+1, line)
			}
		}
	}
	if scanned == 0 || !sawRunGo {
		t.Fatalf("positive control failed: scanned %d files, run.go matched = %v", scanned, sawRunGo)
	}
}
