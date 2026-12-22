package rex

import (
	"fmt"
	"os/exec"
	"reflect"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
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
		return []byte(`{"session_id":"session:` + args[2] + `"}`), nil
	}
	return nil, fmt.Errorf("unexpected rex call: %v", args)
}

// Concurrent EnsurePool calls (restoreMissionsConcurrently) must create the
// pool once.
func TestEnsureSessionSerialised(t *testing.T) {
	f := &concurrentFake{}
	b := NewBackend("pool", "", nopLogger{})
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

func TestRexTitleCarriesStatusIsTrue(t *testing.T) {
	if !newTestBackend(&fakeRex{}).TitleCarriesStatus() {
		t.Fatal("Rex tab names carry the status emoji")
	}
}

// setTitleLastArgv calls SetTitle and returns the last rex argv. wantLabel is
// the label the rename must carry; the fake rejects any other argv.
func setTitleLastArgv(t *testing.T, title, wantLabel string) []string {
	t.Helper()
	f := &fakeRex{answers: map[string][]byte{
		inspectW1:  inspectJSON("session:w", "window:x"),
		lsWindowsW: windowsJSON("block:w1"),
		"--autostart=false window rename -s session:w window:x -- " + wantLabel: nil,
	}}
	applied, err := newTestBackend(f).SetTitle("block:w1", title)
	if !applied || err != nil {
		t.Fatalf("applied=%v err=%v", applied, err)
	}
	return f.calls[len(f.calls)-1]
}

func TestSetTitleStripsControlCharacters(t *testing.T) {
	last := setTitleLastArgv(t, "a\x1b[31mb\nc\x07", "a[31mbc")
	if got := last[len(last)-1]; got != "a[31mbc" {
		t.Fatalf("label = %q, want %q", got, "a[31mbc")
	}
	if last[len(last)-2] != "--" {
		t.Fatalf("-- must precede the label, argv = %q", last)
	}
}

func TestSetTitleCapsAt128Runes(t *testing.T) {
	last := setTitleLastArgv(t, strings.Repeat("x", 200), strings.Repeat("x", 128))
	if got := len([]rune(last[len(last)-1])); got != 128 {
		t.Fatalf("label has %d runes, want 128", got)
	}
}

func TestSetTitleDropsBidiAndLineSeparators(t *testing.T) {
	for _, r := range []rune{0x202A, 0x202B, 0x202C, 0x202D, 0x202E, 0x2066, 0x2067, 0x2068, 0x2069, 0x200E, 0x200F, 0x061C, 0x2028, 0x2029} {
		if got := sanitizeLabel("a" + string(r) + "b"); got != "ab" {
			t.Errorf("U+%04X survived: %q", r, got)
		}
	}
}

func TestSanitizeLabelKeepsZWJEmoji(t *testing.T) {
	const emoji = "👩‍💻"
	if got := sanitizeLabel(emoji); got != emoji {
		t.Fatalf("got %q, want %q", got, emoji)
	}
}

func TestSanitizeLabelReplacesInvalidUTF8(t *testing.T) {
	got := sanitizeLabel("a\xffb")
	if got != "a�b" || !utf8.ValidString(got) {
		t.Fatalf("got %q", got)
	}
}

func TestSetTitleSkipsEmptyLabel(t *testing.T) {
	f := &fakeRex{answers: map[string][]byte{}}
	applied, err := newTestBackend(f).SetTitle("block:w1", "\x1b\n\x07")
	if applied || err != nil {
		t.Fatalf("applied=%v err=%v", applied, err)
	}
	if len(f.calls) != 0 {
		t.Fatalf("rex was called: %q", f.calls)
	}
}
