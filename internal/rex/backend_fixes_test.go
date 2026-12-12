package rex

import (
	"fmt"
	"os/exec"
	"reflect"
	"strings"
	"sync"
	"testing"
)

const unlabelledID = "session:01a26bf5-0000-7000-8000-000000000001"

// EnsureSession must treat a session's ID as its name, because SessionOfPane
// and LinkedSessions name an unlabelled session by its ID.
func TestEnsureSessionMatchesSessionID(t *testing.T) {
	f := &fakeRex{answers: map[string][]byte{
		"--autostart=false ls --json": []byte(`{"sessions":[{"session_id":"` + unlabelledID + `","label":""}]}`),
	}}
	if err := newTestBackend(f).EnsureSession(unlabelledID); err != nil {
		t.Fatal(err)
	}
	for _, c := range f.calls {
		if c[1] == "new" {
			t.Fatalf("EnsureSession created a session for an existing ID: %v", c)
		}
	}
}

// An ID-shaped name that matches no session is never created as a label:
// that would leave a junk "session:<uuid>" session behind.
func TestEnsureSessionNeverCreatesIDShapedName(t *testing.T) {
	f := &fakeRex{answers: map[string][]byte{
		"--autostart=false ls --json": []byte(`{"sessions":[]}`),
	}}
	if err := newTestBackend(f).EnsureSession(unlabelledID); err != nil {
		t.Fatalf("want nil so the later move reports the real error, got %v", err)
	}
	for _, c := range f.calls {
		if c[1] == "new" {
			t.Fatalf("EnsureSession ran rex new for an ID-shaped name: %v", c)
		}
	}
}

// concurrentFake is goroutine-safe and its ls reflects sessions created by new.
type concurrentFake struct {
	mu       sync.Mutex
	sessions []string
	news     int
}

func (f *concurrentFake) run(args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch args[1] {
	case "ls":
		var parts []string
		for _, s := range f.sessions {
			parts = append(parts, fmt.Sprintf(`{"session_id":"session:%s","label":"%s"}`, s, s))
		}
		return []byte(`{"sessions":[` + strings.Join(parts, ",") + `]}`), nil
	case "new":
		f.news++
		f.sessions = append(f.sessions, args[2])
		return nil, nil
	}
	return nil, fmt.Errorf("unexpected rex call: %v", args)
}

// Concurrent EnsurePool calls (restoreMissionsConcurrently) must create the
// pool once.
func TestEnsureSessionSerialised(t *testing.T) {
	f := &concurrentFake{}
	b := NewBackend("pool", nopLogger{})
	b.run = f.run
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := b.EnsurePool(); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if f.news != 1 {
		t.Fatalf("rex new ran %d times, want 1", f.news)
	}
}

// Rex reports why it failed on stderr; the error must carry it.
func TestOutputWithStderrIncludesStderr(t *testing.T) {
	_, err := outputWithStderr(exec.Command("sh", "-c", "echo '  no such session  ' >&2; exit 1"))
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "no such session") {
		t.Fatalf("error %q lacks stderr", err.Error())
	}
	out, err := outputWithStderr(exec.Command("sh", "-c", "echo ok"))
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

// A title starting with "-" must not be parsed as a flag: "--" ends rex's
// options (verified live, see the fix report).
func TestSetTitleArgvEndsOptions(t *testing.T) {
	f := &fakeRex{answers: map[string][]byte{
		inspectW1:  inspectJSON("session:w", "window:x"),
		lsWindowsW: windowsJSON("block:w1"),
		"--autostart=false window rename -s session:w window:x -- -x title": nil,
	}}
	applied, err := newTestBackend(f).SetTitle("block:w1", "-x title")
	if !applied || err != nil {
		t.Fatalf("applied=%v err=%v", applied, err)
	}
	last := f.calls[len(f.calls)-1]
	want := []string{"--autostart=false", "window", "rename", "-s", "session:w", "window:x", "--", "-x title"}
	if !reflect.DeepEqual(last, want) {
		t.Fatalf("argv = %q, want %q", last, want)
	}
}
