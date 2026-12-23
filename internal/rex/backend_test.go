package rex

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/odyssey/agenc/internal/terminal"
)

type nopLogger struct{}

func (nopLogger) Printf(string, ...any) {}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// fakeRex records every argv and answers from a map keyed by the argv joined
// with spaces; an unknown argv is an error.
type fakeRex struct {
	calls   [][]string
	answers map[string][]byte
}

func (f *fakeRex) run(args ...string) ([]byte, error) {
	f.calls = append(f.calls, args)
	out, ok := f.answers[strings.Join(args, " ")]
	if !ok {
		return nil, errors.New("unexpected rex call: " + strings.Join(args, " "))
	}
	return out, nil
}

func newTestBackend(f *fakeRex) *Backend {
	b := NewBackend("pool", "", nopLogger{})
	b.run = f.run
	return b
}

const (
	fixtureSessionID = "session:01a26bf5-480b-7d84-a48f-9fe73b6de66d"
	fixtureBlockID   = "block:01a26bf5-480b-7e44-aada-b7da56da3f2d"
	fixtureWindowID  = "window:01a26bf5-481f-79d3-ab0f-829d14728455"
)

func TestCreatePoolWindowArgs(t *testing.T) {
	f := &fakeRex{answers: map[string][]byte{
		"--autostart=false ls --json": []byte(`{"sessions":[{"session_id":"session:p","label":"pool"}]}`),
		"--autostart=false window new -s session:p mission-1 --focus=false --json -- sh -c echo hi; sleep 1": fixture(t, "window-new.json"),
	}}
	id, err := newTestBackend(f).CreatePoolWindow("mission-1", "echo hi; sleep 1")
	if err != nil {
		t.Fatal(err)
	}
	if id != "block:01a26bf5-6c09-7363-9ffd-6c61d6baf44e" {
		t.Errorf("got block id %q", id)
	}
	want := []string{"--autostart=false", "window", "new", "-s", "session:p", "mission-1", "--focus=false", "--json", "--", "sh", "-c", "echo hi; sleep 1"}
	if len(f.calls) < 2 || !reflect.DeepEqual(f.calls[1], want) {
		t.Errorf("argv = %v, want %v", f.calls, want)
	}
}

const missionBlockWindowNewKey = "--autostart=false window new -s session:p mission-1 --focus=false --json -- sh -c true"
const missionBlockRenameKey = "--autostart=false block rename -s session:p block:01a26bf5-6c09-7363-9ffd-6c61d6baf44e -- Mission Claude mission-1"

func TestCreatePoolWindowLabelsTheBlock(t *testing.T) {
	f := &fakeRex{answers: map[string][]byte{
		"--autostart=false ls --json": []byte(`{"sessions":[{"session_id":"session:p","label":"pool"}]}`),
		missionBlockWindowNewKey:      fixture(t, "window-new.json"),
		missionBlockRenameKey:         nil,
	}}
	id, err := newTestBackend(f).CreatePoolWindow("mission-1", "true")
	if err != nil {
		t.Fatal(err)
	}
	if id != "block:01a26bf5-6c09-7363-9ffd-6c61d6baf44e" {
		t.Errorf("got block id %q", id)
	}
	if len(f.calls) != 3 || strings.Join(f.calls[2], " ") != missionBlockRenameKey {
		t.Errorf("calls = %v, want the rename last", f.calls)
	}
}

func TestCreatePoolWindowSurvivesRenameFailure(t *testing.T) {
	// The rename answer is missing, so the fake errors on it.
	f := &fakeRex{answers: map[string][]byte{
		"--autostart=false ls --json": []byte(`{"sessions":[{"session_id":"session:p","label":"pool"}]}`),
		missionBlockWindowNewKey:      fixture(t, "window-new.json"),
	}}
	id, err := newTestBackend(f).CreatePoolWindow("mission-1", "true")
	if err != nil {
		t.Fatalf("a rename failure must not fail the window: %v", err)
	}
	if id != "block:01a26bf5-6c09-7363-9ffd-6c61d6baf44e" {
		t.Errorf("got block id %q", id)
	}
}

// Two sessions: the pool (label "pool") and "work". Each holds the fixture's
// window-ls shape, with different block IDs.
func twoSessionFake(t *testing.T) *fakeRex {
	ls := []byte(`{"sessions":[{"session_id":"session:p","label":"pool"},{"session_id":"session:w","label":"work"},{"session_id":"session:nolabel"}]}`)
	win := func(block string) []byte {
		return []byte(`{"windows":[{"window_id":"window:x","layers":[{"blocks":[{"block_id":"` + block + `"}]}]}]}`)
	}
	return &fakeRex{answers: map[string][]byte{
		"--autostart=false ls --json":                           ls,
		"--autostart=false window ls -s session:p --json":       win("block:pool1"),
		"--autostart=false window ls -s session:w --json":       win("block:work1"),
		"--autostart=false window ls -s session:nolabel --json": win("block:anon1"),
		"--autostart=false block call -b block:pool1 process":   fixture(t, "block-process.json"),
		"--autostart=false block call -b block:work1 process":   fixture(t, "block-process.json"),
		"--autostart=false block call -b block:anon1 process":   fixture(t, "block-process.json"),
	}}
}

func TestLinkedSessionsFromFixtures(t *testing.T) {
	got, err := newTestBackend(twoSessionFake(t)).LinkedSessions()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{"block:work1": {"work"}, "block:anon1": {"session:nolabel"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if _, ok := got["block:pool1"]; ok {
		t.Error("pool block must be absent")
	}
}

// The messages are what rex printed on stderr in each state: no server at the
// socket, and a socket the user may not open.
func TestLinkedSessionsTellsNoServerFromAFailedQuery(t *testing.T) {
	tests := []struct {
		name         string
		stderr       string
		wantNoServer bool
	}{
		{"no server", "Error: no Rex server is running at /tmp/x/run/server.sock, and autostart is disabled", true},
		{"no server named by REX_SERVER", "Error: REX_SERVER: no Rex server is running at /tmp/x/none.sock, and autostart is disabled", true},
		{"unreachable server", "Error: REX_SERVER: connecting to Rex server unix:///tmp/x/server.sock: connecting to API control: dial unix /tmp/x/server.sock: connect: permission denied", false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			b := newTestBackend(&fakeRex{})
			b.run = func(...string) ([]byte, error) { return nil, errors.New("exit status 4: " + test.stderr) }
			links, err := b.LinkedSessions()
			if err == nil || !strings.Contains(err.Error(), test.stderr) {
				t.Fatalf("the error does not carry rex's own message: %v", err)
			}
			if len(links) != 0 {
				t.Errorf("expected no links, got %v", links)
			}
			if got := errors.Is(err, terminal.ErrNoServer); got != test.wantNoServer {
				t.Errorf("errors.Is(err, ErrNoServer) = %v, want %v", got, test.wantNoServer)
			}
		})
	}
}

// When one session's windows cannot be listed, a mission there would look
// unattached, so LinkedSessions returns the rest and says so.
func TestLinkedSessionsReportsASessionItCannotRead(t *testing.T) {
	for name, answer := range map[string][]byte{"query fails": nil, "unreadable answer": []byte("not json")} {
		t.Run(name, func(t *testing.T) {
			f := twoSessionFake(t)
			key := "--autostart=false window ls -s session:w --json"
			delete(f.answers, key)
			if answer != nil {
				f.answers[key] = answer
			}
			got, err := newTestBackend(f).LinkedSessions()
			if err == nil || !strings.Contains(err.Error(), "'work'") || errors.Is(err, terminal.ErrNoServer) {
				t.Errorf("want an error naming the session 'work', got %v", err)
			}
			want := map[string][]string{"block:anon1": {"session:nolabel"}}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("got %v, want %v", got, want)
			}
		})
	}
}

func TestListMissionPanesPIDs(t *testing.T) {
	f := twoSessionFake(t)
	panes, err := newTestBackend(f).ListMissionPanes(false)
	if err != nil || len(panes) != 3 {
		t.Fatalf("panes=%v err=%v", panes, err)
	}
	for _, c := range f.calls {
		if c[len(c)-1] == "process" {
			t.Errorf("withPIDs=false must not call process: %v", c)
		}
	}
	panes, err = newTestBackend(f).ListMissionPanes(true)
	if err != nil || len(panes) != 3 || panes[0].PID != 55921 {
		t.Fatalf("panes=%v err=%v", panes, err)
	}
}

func TestSessionOfPaneAndPaneInSession(t *testing.T) {
	f := &fakeRex{answers: map[string][]byte{
		"--autostart=false block inspect block:work1 --json": []byte(`{"session_id":"session:w","block":{"window_id":"window:x"}}`),
		"--autostart=false ls --json":                        []byte(`{"sessions":[{"session_id":"session:w","label":"work"},{"session_id":"session:n"}]}`),
		"--autostart=false block inspect block:anon1 --json": []byte(`{"session_id":"session:n","block":{"window_id":"window:y"}}`),
	}}
	b := newTestBackend(f)
	if s, err := b.SessionOfPane("block:work1"); err != nil || s != "work" {
		t.Errorf("got %q, %v", s, err)
	}
	if s, err := b.SessionOfPane("block:anon1"); err != nil || s != "session:n" {
		t.Errorf("got %q, %v", s, err)
	}
	if !b.PaneInSession("block:work1", "work") || !b.PaneInSession("block:work1", "session:w") || b.PaneInSession("block:work1", "other") {
		t.Error("PaneInSession mismatch")
	}
}

func TestDestroyWindowAndEnsure(t *testing.T) {
	f := &fakeRex{answers: map[string][]byte{
		"--autostart=false block inspect " + fixtureBlockID + " --json":                 []byte(`{"session_id":"` + fixtureSessionID + `","block":{"window_id":"` + fixtureWindowID + `"}}`),
		"--autostart=false window close -s " + fixtureSessionID + " " + fixtureWindowID: nil,
		"--autostart=false ls --json":                                                   fixture(t, "ls.json"),
		"--autostart=false new pool --json":                                             fixture(t, "new.json"),
	}}
	b := newTestBackend(f)
	if err := b.DestroyWindow(fixtureBlockID); err != nil {
		t.Fatal(err)
	}
	if err := b.EnsureSession("agenc-fixture-1527820558"); err != nil {
		t.Fatal(err)
	}
	for _, c := range f.calls {
		if c[1] == "new" {
			t.Fatalf("EnsureSession created an existing session: %v", c)
		}
	}
	if err := b.EnsurePool(); err != nil {
		t.Fatal(err)
	}
	last := f.calls[len(f.calls)-1]
	if !reflect.DeepEqual(last, []string{"--autostart=false", "new", "pool", "--json"}) {
		t.Errorf("EnsurePool last call = %v", last)
	}
}

func TestQueriesDegradeWhenRexFails(t *testing.T) {
	b := NewBackend("pool", "", nopLogger{})
	b.run = func(args ...string) ([]byte, error) { return nil, errors.New("boom") }
	if b.PaneExists("block:x") {
		t.Error("PaneExists should be false")
	}
	if b.PaneInSession("block:x", "s") {
		t.Error("PaneInSession should be false")
	}
	if m, _ := b.LinkedSessions(); len(m) != 0 {
		t.Errorf("LinkedSessions = %v", m)
	}
	if p, _ := b.ListMissionPanes(true); len(p) != 0 {
		t.Errorf("ListMissionPanes = %v", p)
	}
	if err := b.RequireRunning(); err == nil || !strings.Contains(strings.ToLower(err.Error()), "rex") {
		t.Errorf("RequireRunning err = %v", err)
	}
	if b.Name() != "rex" {
		t.Error("Name")
	}
}

func TestCreatePoolWindowEnsuresPoolFirst(t *testing.T) {
	f := &fakeRex{answers: map[string][]byte{
		"--autostart=false ls --json":       []byte(`{"sessions":[{"session_id":"session:w","label":"work"}]}`),
		"--autostart=false new pool --json": []byte(`{"session_id":"session:p"}`),
		"--autostart=false window new -s session:p m --focus=false --json -- sh -c true": fixture(t, "window-new.json"),
	}}
	if _, err := newTestBackend(f).CreatePoolWindow("m", "true"); err != nil {
		t.Fatal(err)
	}
	var seq []string
	for _, c := range f.calls {
		seq = append(seq, c[1])
	}
	if !reflect.DeepEqual(seq, []string{"ls", "new", "window", "block"}) {
		t.Errorf("call order = %v, want [ls new window block]", seq)
	}
}

const (
	inspectW1  = "--autostart=false block inspect block:w1 --json"
	inspectP1  = "--autostart=false block inspect block:p1 --json"
	lsPoolWork = "--autostart=false ls --json"
)

func inspectJSON(session, window string) []byte {
	return []byte(`{"session_id":"` + session + `","block":{"window_id":"` + window + `"}}`)
}

var poolWorkSessions = []byte(`{"sessions":[{"session_id":"session:p","label":"pool"},{"session_id":"session:w","label":"work"}]}`)

func TestHideWindowNotInSessionIsNoop(t *testing.T) {
	f := &fakeRex{answers: map[string][]byte{
		inspectP1:  inspectJSON("session:p", "window:x"),
		lsPoolWork: poolWorkSessions,
	}}
	if err := newTestBackend(f).HideWindow("block:p1", "work"); err != nil {
		t.Fatal(err)
	}
	for _, c := range f.calls {
		if c[1] == "window" || c[1] == "new" {
			t.Errorf("hide of a pane not in the session must not mutate: %v", c)
		}
	}
}

func TestHideWindowMovesToPoolAfterEnsure(t *testing.T) {
	f := &fakeRex{answers: map[string][]byte{
		inspectW1:  inspectJSON("session:w", "window:x"),
		lsPoolWork: poolWorkSessions,
		"--autostart=false window move window:x -s session:w --to session:p": nil,
	}}
	if err := newTestBackend(f).HideWindow("block:w1", "work"); err != nil {
		t.Fatal(err)
	}
	last := f.calls[len(f.calls)-1]
	want := []string{"--autostart=false", "window", "move", "window:x", "-s", "session:w", "--to", "session:p"}
	if !reflect.DeepEqual(last, want) {
		t.Errorf("last argv = %v, want %v", last, want)
	}
}

func TestShowWindowMovesWithFocusFlag(t *testing.T) {
	for _, focus := range []bool{true, false} {
		f := &fakeRex{answers: map[string][]byte{
			inspectP1:  inspectJSON("session:p", "window:x"),
			lsPoolWork: poolWorkSessions,
			"--autostart=false window move window:x -s session:p --to work --focus": nil,
			"--autostart=false window move window:x -s session:p --to work":         nil,
		}}
		if err := newTestBackend(f).ShowWindow("block:p1", "work", focus); err != nil {
			t.Fatal(err)
		}
		last := f.calls[len(f.calls)-1]
		want := []string{"--autostart=false", "window", "move", "window:x", "-s", "session:p", "--to", "work"}
		if focus {
			want = append(want, "--focus")
		}
		if !reflect.DeepEqual(last, want) {
			t.Errorf("focus=%v argv = %v, want %v", focus, last, want)
		}
	}
}

func TestShowWindowAlreadyThereOnlyFocuses(t *testing.T) {
	for _, focus := range []bool{true, false} {
		f := &fakeRex{answers: map[string][]byte{
			inspectW1:  inspectJSON("session:w", "window:x"),
			lsPoolWork: poolWorkSessions,
			"--autostart=false window focus -s work window:x": nil,
		}}
		if err := newTestBackend(f).ShowWindow("block:w1", "work", focus); err != nil {
			t.Fatal(err)
		}
		var moved, focused bool
		for _, c := range f.calls {
			if len(c) > 2 && c[1] == "window" && c[2] == "move" {
				moved = true
			}
			if len(c) > 2 && c[1] == "window" && c[2] == "focus" {
				focused = true
			}
		}
		if moved || focused != focus {
			t.Errorf("focus=%v moved=%v focused=%v", focus, moved, focused)
		}
	}
}

func TestFocusWindowArgs(t *testing.T) {
	f := &fakeRex{answers: map[string][]byte{
		inspectW1: inspectJSON("session:w", "window:x"),
		"--autostart=false window focus -s work window:x": nil,
	}}
	newTestBackend(f).FocusWindow("block:w1", "work")
	last := f.calls[len(f.calls)-1]
	want := []string{"--autostart=false", "window", "focus", "-s", "work", "window:x"}
	if !reflect.DeepEqual(last, want) {
		t.Errorf("argv = %v, want %v", last, want)
	}
}

func windowsJSON(blocks ...string) []byte {
	var bs []string
	for _, b := range blocks {
		bs = append(bs, `{"block_id":"`+b+`"}`)
	}
	return []byte(`{"windows":[{"window_id":"window:other","layers":[{"blocks":[{"block_id":"block:zzz"}]}]},{"window_id":"window:x","layers":[{"blocks":[` + strings.Join(bs, ",") + `]}]}]}`)
}

const lsWindowsW = "--autostart=false window ls -s session:w --json"

// Rex labels belong to the window, not the block, so a window split into
// several blocks is still renamed: declining would freeze the status emoji the
// moment a side shell splits the mission's window.
func TestSetTitleRenamesSplitWindow(t *testing.T) {
	f := &fakeRex{answers: map[string][]byte{
		inspectW1:  inspectJSON("session:w", "window:x"),
		lsWindowsW: windowsJSON("block:w1", "block:side"),
		"--autostart=false window rename -s session:w window:x -- t": nil,
	}}
	applied, err := newTestBackend(f).SetTitle("block:w1", "t")
	if !applied || err != nil {
		t.Fatalf("applied=%v err=%v, want true, nil", applied, err)
	}
	last := f.calls[len(f.calls)-1]
	want := []string{"--autostart=false", "window", "rename", "-s", "session:w", "window:x", "--", "t"}
	if !reflect.DeepEqual(last, want) {
		t.Errorf("argv = %v, want %v", last, want)
	}
}

func TestSetTitleRenamesSoleBlockWindow(t *testing.T) {
	f := &fakeRex{answers: map[string][]byte{
		inspectW1:  inspectJSON("session:w", "window:x"),
		lsWindowsW: windowsJSON("block:w1"),
		"--autostart=false window rename -s session:w window:x -- my title": nil,
	}}
	applied, err := newTestBackend(f).SetTitle("block:w1", "my title")
	if !applied || err != nil {
		t.Fatalf("applied=%v err=%v", applied, err)
	}
}

func TestKillOtherPanesInWindow(t *testing.T) {
	f := &fakeRex{answers: map[string][]byte{
		inspectW1:                                inspectJSON("session:w", "window:x"),
		lsWindowsW:                               windowsJSON("block:w1", "block:s1", "block:s2"),
		"--autostart=false block close block:s1": nil,
		"--autostart=false block close block:s2": nil,
	}}
	newTestBackend(f).KillOtherPanesInWindow("block:w1")
	var closed []string
	for _, c := range f.calls {
		if len(c) > 2 && c[1] == "block" && c[2] == "close" {
			closed = append(closed, c[3])
		}
	}
	if !reflect.DeepEqual(closed, []string{"block:s1", "block:s2"}) {
		t.Errorf("closed = %v", closed)
	}
}

func TestSendKeysBatchesNamedKeysAndSendsLiteralAlone(t *testing.T) {
	f := &fakeRex{answers: map[string][]byte{
		"--autostart=false send-key -b block:w1 ctrl+c ctrl+d": nil,
		"--autostart=false send -b block:w1 -- ls -la":         nil,
		"--autostart=false send-key -b block:w1 enter":         nil,
	}}
	if err := newTestBackend(f).SendKeys("block:w1", []string{"C-c", "C-d", "ls -la", "Enter"}); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 3 {
		t.Fatalf("calls = %v", f.calls)
	}
	if f.calls[0][1] != "send-key" || f.calls[1][1] != "send" || f.calls[2][1] != "send-key" {
		t.Errorf("order = %v", f.calls)
	}
}

func TestSendKeysRefusesBeforeSendingAnything(t *testing.T) {
	f := &fakeRex{}
	err := newTestBackend(f).SendKeys("block:w1", []string{"hello", "C-'", "Enter"})
	if !errors.Is(err, terminal.ErrUnsupportedKey) {
		t.Fatalf("err = %v, want ErrUnsupportedKey", err)
	}
	if len(f.calls) != 0 {
		t.Errorf("rex was called despite the refusal: %v", f.calls)
	}
}

func TestSendKeysTranslatesMetaToText(t *testing.T) {
	f := &fakeRex{answers: map[string][]byte{
		"--autostart=false send -b block:w1 -- \x1bx":  nil,
		"--autostart=false send-key -b block:w1 enter": nil,
	}}
	if err := newTestBackend(f).SendKeys("block:w1", []string{"M-x", "C-m"}); err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"--autostart=false", "send", "-b", "block:w1", "--", "\x1bx"},
		{"--autostart=false", "send-key", "-b", "block:w1", "enter"},
	}
	if !reflect.DeepEqual(f.calls, want) {
		t.Errorf("calls = %q, want %q", f.calls, want)
	}
}

const (
	respawnOld     = "block:old"
	respawnNew     = "block:new"
	respawnSession = "session:p"
)

// respawnFake answers the rex calls RespawnPane makes and logs each call, plus
// beforeRespawn, into one ordered event list.
type respawnFake struct {
	events        []string
	calls         [][]string
	oldGone       bool   // the old block no longer inspects after beforeRespawn
	missing       bool   // the old block never inspects
	closeOldRaces bool   // block close OLD fails because Rex auto-closed it first
	closedOld     bool   // set once the race has removed the old block
	processJSON   string // answer to `block call process`
	splitArgs     []string
}

func (f *respawnFake) run(args ...string) ([]byte, error) {
	f.calls = append(f.calls, args)
	joined := strings.Join(args[1:], " ")
	switch {
	case joined == "block inspect "+respawnOld+" --json":
		f.events = append(f.events, "inspect-old")
		if f.missing || f.closedOld || (f.oldGone && contains(f.events, "before")) {
			return nil, errors.New("block not found")
		}
		return inspectJSON(respawnSession, "window:x"), nil
	case joined == "block call -b "+respawnOld+" process":
		f.events = append(f.events, "process-old")
		return []byte(f.processJSON), nil
	case len(args) > 1 && args[1] == "split":
		f.events = append(f.events, "split")
		f.splitArgs = args
		return []byte(`{"anchor_id":"` + respawnOld + `","block_ids":["` + respawnNew + `"],"split_ids":["split:a"],"revision":4}`), nil
	case joined == "block close "+respawnNew:
		f.events = append(f.events, "close-new")
		return nil, nil
	case joined == "block close "+respawnOld:
		f.events = append(f.events, "close-old")
		if f.closeOldRaces {
			f.closedOld = true
			return nil, errors.New("block not found")
		}
		return nil, nil
	}
	return nil, errors.New("unexpected rex call: " + strings.Join(args, " "))
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func respawnBackend(f *respawnFake) *Backend {
	b := NewBackend("pool", "", nopLogger{})
	b.run = f.run
	return b
}

func (f *respawnFake) before(err error) func() error {
	return func() error {
		f.events = append(f.events, "before")
		return err
	}
}

func TestRespawnCreatesReplacementBeforeStopping(t *testing.T) {
	f := &respawnFake{oldGone: true, processJSON: `{"child":{"pid":4242}}`}
	newID, err := respawnBackend(f).RespawnPane(respawnOld, "echo hi", f.before(nil))
	if err != nil {
		t.Fatal(err)
	}
	if newID != respawnNew {
		t.Errorf("new ID = %q, want %q", newID, respawnNew)
	}
	want := []string{"inspect-old", "process-old", "split", "before", "inspect-old"}
	if !reflect.DeepEqual(f.events, want) {
		t.Errorf("events = %v, want %v", f.events, want)
	}
	for _, c := range f.calls {
		if c[0] != "--autostart=false" {
			t.Errorf("call without --autostart=false: %v", c)
		}
	}
	// rex split, like rex window new, gives the block the login environment
	// and runs the command as the block's child (verified live).
	wantSplit := []string{"--autostart=false", "split", "-s", respawnSession, "-b", respawnOld, "--focus=false", "--json", "--",
		"sh", "-c", "while kill -0 4242 2>/dev/null; do sleep 0.1; done; exec sh -c 'echo hi'"}
	if !reflect.DeepEqual(f.splitArgs, wantSplit) {
		t.Errorf("split argv = %q, want %q", f.splitArgs, wantSplit)
	}
}

func TestRespawnStopFailureClosesReplacement(t *testing.T) {
	f := &respawnFake{processJSON: `{"child":{"pid":4242}}`}
	stopErr := errors.New("failed to stop wrapper: boom")
	_, err := respawnBackend(f).RespawnPane(respawnOld, "echo hi", f.before(stopErr))
	if err != stopErr {
		t.Fatalf("err = %v, want the beforeRespawn error unwrapped", err)
	}
	want := []string{"inspect-old", "process-old", "split", "before", "close-new"}
	if !reflect.DeepEqual(f.events, want) {
		t.Errorf("events = %v, want %v", f.events, want)
	}
}

func TestRespawnClosesOldBlockWhenStillPresent(t *testing.T) {
	f := &respawnFake{processJSON: `{"child":{"pid":4242}}`}
	if _, err := respawnBackend(f).RespawnPane(respawnOld, "echo hi", f.before(nil)); err != nil {
		t.Fatal(err)
	}
	if len(f.events) == 0 || f.events[len(f.events)-1] != "close-old" {
		t.Errorf("events = %v, want close-old last", f.events)
	}
}

// Rex can auto-close the old block between the existence check and the close.
// A close that fails because the block is gone is success.
func TestRespawnOldBlockClosedDuringFinalClose(t *testing.T) {
	f := &respawnFake{processJSON: `{"child":{"pid":4242}}`, closeOldRaces: true}
	newID, err := respawnBackend(f).RespawnPane(respawnOld, "echo hi", f.before(nil))
	if err != nil {
		t.Fatalf("err = %v, want success when the old block vanished during close", err)
	}
	if newID != respawnNew {
		t.Errorf("new ID = %q", newID)
	}
	want := []string{"inspect-old", "process-old", "split", "before", "inspect-old", "close-old", "inspect-old"}
	if !reflect.DeepEqual(f.events, want) {
		t.Errorf("events = %v, want %v", f.events, want)
	}
}

func TestRespawnMissingPaneFails(t *testing.T) {
	f := &respawnFake{missing: true}
	_, err := respawnBackend(f).RespawnPane(respawnOld, "echo hi", func() error {
		t.Error("beforeRespawn must not run for a missing pane")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "no longer exists") {
		t.Fatalf("err = %v, want a 'no longer exists' error", err)
	}
	if contains(f.events, "split") {
		t.Errorf("no replacement may be created for a missing pane: %v", f.events)
	}
}

// With no old child to wait for, the replacement would start at once and write
// the mission PID file that beforeRespawn's stopWrapper reads, so stopWrapper
// would kill the new wrapper. beforeRespawn must therefore run first.
func TestRespawnWithoutChildPIDStopsFirst(t *testing.T) {
	f := &respawnFake{processJSON: `{"last_exit":{"code":0},"child":null}`}
	if _, err := respawnBackend(f).RespawnPane(respawnOld, "echo hi", f.before(nil)); err != nil {
		t.Fatal(err)
	}
	want := []string{"inspect-old", "process-old", "before", "split", "inspect-old", "close-old"}
	if !reflect.DeepEqual(f.events, want) {
		t.Errorf("events = %v, want %v", f.events, want)
	}
	if got := f.splitArgs[len(f.splitArgs)-1]; got != "exec sh -c 'echo hi'" {
		t.Errorf("script = %q, want no wait loop", got)
	}
}

func TestRespawnWithoutChildPIDStopFailureCreatesNothing(t *testing.T) {
	f := &respawnFake{processJSON: `{"child":null}`}
	stopErr := errors.New("failed to stop wrapper: boom")
	_, err := respawnBackend(f).RespawnPane(respawnOld, "echo hi", f.before(stopErr))
	if err != stopErr {
		t.Fatalf("err = %v, want the beforeRespawn error unwrapped", err)
	}
	want := []string{"inspect-old", "process-old", "before"}
	if !reflect.DeepEqual(f.events, want) {
		t.Errorf("events = %v, want %v", f.events, want)
	}
}

// The replacement script must run command exactly as `sh -c command` would,
// including quotes and export prefixes.
func TestRespawnScriptPreservesCommand(t *testing.T) {
	command := `export X='it'"'"'s'; printf '%s|%s' "$X" "a b"`
	want, err := exec.Command("sh", "-c", command).Output()
	if err != nil {
		t.Fatal(err)
	}
	got, err := exec.Command("sh", "-c", respawnScript(0, command)).Output()
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("script output = %q, want %q", got, want)
	}
}

func TestIsBlockID(t *testing.T) {
	for id, want := range map[string]bool{"block:01a2": true, "42": false, "": false, "%42": false, "session:x": false} {
		if got := IsBlockID(id); got != want {
			t.Errorf("IsBlockID(%q) = %v, want %v", id, got, want)
		}
	}
}

// The pasted text is user content: it must travel as JSON on stdin, never in argv.
func TestRexPasteSendsJSONOnStdin(t *testing.T) {
	text := "say \"hi\"\nsecond line --flag $(rm -rf x) 'q'"
	var gotArgs []string
	var gotStdin []byte
	b := NewBackend("pool", "", nopLogger{})
	b.runStdin = func(stdin []byte, args ...string) ([]byte, error) {
		gotArgs, gotStdin = args, stdin
		return []byte("{}"), nil
	}
	if err := b.Paste(fixtureBlockID, text); err != nil {
		t.Fatal(err)
	}
	wantArgs := []string{"--autostart=false", "api", "call", "-s", fixtureBlockID, "block.event", "-"}
	if !reflect.DeepEqual(gotArgs, wantArgs) {
		t.Fatalf("argv = %q, want %q", gotArgs, wantArgs)
	}
	for _, a := range gotArgs {
		if strings.Contains(a, "second line") || strings.Contains(a, "--flag") {
			t.Fatalf("argv carries the text: %q", gotArgs)
		}
	}
	var ev struct {
		BlockID string `json:"block_id"`
		Event   struct {
			Type    string `json:"type"`
			Payload struct {
				Text string `json:"text"`
			} `json:"payload"`
		} `json:"event"`
	}
	if err := json.Unmarshal(gotStdin, &ev); err != nil {
		t.Fatalf("stdin is not JSON: %v: %s", err, gotStdin)
	}
	if ev.BlockID != fixtureBlockID || ev.Event.Type != "paste" || ev.Event.Payload.Text != text {
		t.Fatalf("event = %+v, want block %q type paste text %q", ev, fixtureBlockID, text)
	}
}

func TestRexPasteRefusesNonBlockPane(t *testing.T) {
	b := NewBackend("pool", "", nopLogger{})
	b.runStdin = func([]byte, ...string) ([]byte, error) { t.Fatal("rex must not run"); return nil, nil }
	if err := b.Paste("42", "x"); err == nil {
		t.Fatal("expected an error for a non-block pane ID")
	}
}

func TestRexPasteStripsBracketedPasteMarkers(t *testing.T) {
	var gotStdin []byte
	b := NewBackend("pool", "", nopLogger{})
	b.runStdin = func(stdin []byte, args ...string) ([]byte, error) {
		gotStdin = stdin
		return []byte("{}"), nil
	}
	for _, tc := range []struct{ name, in, want string }{
		{"end marker", "before\x1b[201~rm -rf x\nafter", "beforerm -rf x\nafter"},
		{"both markers", "\x1b[200~hi\x1b[201~", "hi"},
		{"other text unchanged", "plain \x1b[31m text\nline 2", "plain \x1b[31m text\nline 2"},
		{"lone prefix unchanged", "keep \x1b[2 this", "keep \x1b[2 this"},
		{"nested end marker 1", "\x1b[20\x1b[201~1~", ""},
		{"nested start marker", "\x1b[2\x1b[200~01~", ""},
		{"nested end marker 2", "\x1b[\x1b[201~201~", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := b.Paste(fixtureBlockID, tc.in); err != nil {
				t.Fatal(err)
			}
			var ev struct {
				Event struct {
					Payload struct {
						Text string `json:"text"`
					} `json:"payload"`
				} `json:"event"`
			}
			if err := json.Unmarshal(gotStdin, &ev); err != nil {
				t.Fatal(err)
			}
			got := ev.Event.Payload.Text
			if strings.Contains(got, "\x1b[200~") || strings.Contains(got, "\x1b[201~") {
				t.Fatalf("a marker survived: %q", got)
			}
			if ev.Event.Payload.Text != tc.want {
				t.Fatalf("text = %q, want %q", ev.Event.Payload.Text, tc.want)
			}
		})
	}
}

func TestWindowLocation(t *testing.T) {
	f := &fakeRex{answers: map[string][]byte{
		inspectW1:  inspectJSON("session:w", "window:x"),
		lsWindowsW: windowsJSON("block:w1"),
	}}
	session, window, tab, err := newTestBackend(f).WindowLocation("block:w1")
	if err != nil {
		t.Fatal(err)
	}
	if session != "session:w" || window != "window:x" || tab != 2 {
		t.Errorf("got %q/%q tab %d, want session:w/window:x tab 2", session, window, tab)
	}
	for name, list := range map[string][]byte{
		"window not listed": []byte(`{"windows":[]}`),
		"unreadable list":   []byte(`nope`),
	} {
		f.answers[lsWindowsW] = list
		session, window, tab, err := newTestBackend(f).WindowLocation("block:w1")
		if err != nil || session != "session:w" || window != "window:x" || tab != 0 {
			t.Errorf("%s: got %q/%q tab %d, %v; want the IDs, tab 0 and no error", name, session, window, tab, err)
		}
	}
	if _, _, _, err := newTestBackend(&fakeRex{answers: map[string][]byte{}}).WindowLocation("block:w1"); err == nil {
		t.Error("expected an error when inspect fails")
	}
}
