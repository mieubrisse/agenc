package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/terminal"
)

// TestReloadPersistsNewPaneID checks that an in-place reload stores the pane ID
// the backend hands back when it differs from the old one. tmux keeps the pane
// ID across respawn-pane, but another backend may not, and a stale pane ID in
// the DB would orphan the mission from its window.
func TestReloadPersistsNewPaneID(t *testing.T) {
	srv := newIdleTimeoutTestServer(t)
	fake := terminal.NewFake()
	fake.RespawnNewID = "block:new"
	srv.terminal = fake

	mission, err := srv.db.CreateMission("", nil)
	if err != nil {
		t.Fatalf("failed to create mission: %v", err)
	}
	if err := srv.db.SetTmuxPane(mission.ID, "42"); err != nil {
		t.Fatalf("failed to set tmux pane: %v", err)
	}

	// No PID file exists for the mission, so stopWrapper is a no-op and the
	// reload runs end to end against the fake.
	if err := srv.reloadMissionInPlace(mission, "42", ""); err != nil {
		t.Fatalf("reload failed: %v", err)
	}

	reloaded, err := srv.db.GetMission(mission.ID)
	if err != nil || reloaded == nil {
		t.Fatalf("failed to re-read mission: %v", err)
	}
	if reloaded.TmuxPane == nil || *reloaded.TmuxPane != "block:new" {
		t.Fatalf("expected tmux pane %q after reload, got %v", "block:new", reloaded.TmuxPane)
	}
	if fake.Respawned["42"] != 1 {
		t.Errorf("expected pane 42 respawned once, got %d", fake.Respawned["42"])
	}
}

// TestReattachLinkedMissionFocusesWithoutRelinking checks that attaching a
// mission whose window is already linked into the caller's session only
// switches focus to it: linking it again would put a second copy of the
// window into the session.
func TestReattachLinkedMissionFocusesWithoutRelinking(t *testing.T) {
	srv := newIdleTimeoutTestServer(t)
	fake := terminal.NewFake()
	srv.terminal = fake

	mission, err := srv.db.CreateMission("", nil)
	if err != nil {
		t.Fatalf("failed to create mission: %v", err)
	}
	paneID, err := fake.CreatePoolWindow(mission.ShortID, "cmd")
	if err != nil {
		t.Fatalf("failed to create pool window: %v", err)
	}
	if err := fake.ShowWindow(paneID, "cockpit", false); err != nil {
		t.Fatalf("failed to link window: %v", err)
	}
	if err := srv.db.SetTmuxPane(mission.ID, paneID); err != nil {
		t.Fatalf("failed to set tmux pane: %v", err)
	}

	// A live PID (this test process) makes ensureWrapperInPool treat the
	// wrapper as running, so attach does not spawn a fresh pool window.
	if err := os.MkdirAll(config.GetMissionDirpath(srv.agencDirpath, mission.ID), 0o755); err != nil {
		t.Fatalf("failed to create mission dir: %v", err)
	}
	if err := os.WriteFile(config.GetMissionPIDFilepath(srv.agencDirpath, mission.ID), []byte(strconv.Itoa(os.Getpid())), 0o644); err != nil {
		t.Fatalf("failed to write pid file: %v", err)
	}

	fake.Calls = nil
	req := httptest.NewRequest("POST", "/missions/"+mission.ID+"/attach", strings.NewReader(`{"tmux_session":"cockpit"}`))
	req.SetPathValue("id", mission.ID)
	if err := srv.handleAttachMission(httptest.NewRecorder(), req); err != nil {
		t.Fatalf("attach failed: %v", err)
	}

	focused := 0
	for _, call := range fake.Calls {
		switch call {
		case "ShowWindow":
			t.Errorf("re-attach linked the window again; calls: %v", fake.Calls)
		case "FocusWindow":
			focused++
		}
	}
	if focused != 1 {
		t.Errorf("expected one FocusWindow call, got %d; calls: %v", focused, fake.Calls)
	}
}

// TestLinkedPaneIDsDegradesToEmptyOnError checks that a backend failure to
// list linked sessions reads as "nothing attached" rather than blocking the
// caller, matching the degradation the attach guard and idle reaper rely on.
func TestLinkedPaneIDsDegradesToEmptyOnError(t *testing.T) {
	srv := newIdleTimeoutTestServer(t)
	fake := terminal.NewFake()
	srv.terminal = fake

	mission, err := srv.db.CreateMission("", nil)
	if err != nil {
		t.Fatalf("failed to create mission: %v", err)
	}
	// The mission is genuinely attached to a non-pool session, so without the
	// injected error it would be counted; the assertions below can fail.
	paneID, err := fake.CreatePoolWindow(mission.ShortID, "cmd")
	if err != nil {
		t.Fatalf("failed to create pool window: %v", err)
	}
	if err := fake.ShowWindow(paneID, "work", false); err != nil {
		t.Fatalf("failed to link window: %v", err)
	}
	if err := srv.db.SetTmuxPane(mission.ID, paneID); err != nil {
		t.Fatalf("failed to set tmux pane: %v", err)
	}
	fake.Err["LinkedSessions"] = errors.New("no server")

	if linked := srv.linkedPaneIDs(); len(linked) != 0 {
		t.Errorf("expected empty linked set on error, got %v", linked)
	}
	if count := srv.countAttachedToNonPool(); count != 0 {
		t.Errorf("expected attached count 0 on error, got %d", count)
	}
}

// findTmuxExecCalls returns the positions of every exec.Command or
// exec.CommandContext call whose command argument is the string literal "tmux"
// or "rex": both terminal multiplexers are reached only through s.terminal.
// exec.CommandContext takes the context first, so its command is argument 1.
func findTmuxExecCalls(fset *token.FileSet, file *ast.File) []string {
	var hits []string
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pkg, ok := sel.X.(*ast.Ident)
		if !ok || pkg.Name != "exec" {
			return true
		}
		argIdx := -1
		switch sel.Sel.Name {
		case "Command":
			argIdx = 0
		case "CommandContext":
			argIdx = 1
		}
		if argIdx < 0 || len(call.Args) <= argIdx {
			return true
		}
		lit, ok := call.Args[argIdx].(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		if value, err := strconv.Unquote(lit.Value); err == nil && (value == "tmux" || value == "rex") {
			hits = append(hits, fset.Position(call.Pos()).String())
		}
		return true
	})
	return hits
}

// TestNoTmuxExecInServerPackage guards the seam: mission pane and window
// operations go through s.terminal, so no non-test file in this package may run
// tmux or rex directly.
//
// Blind spot: it catches only a literal exec.Command or exec.CommandContext
// call whose command is the string "tmux" or "rex" inside internal/server.
// Either reached through a helper package or through a variable passes it.
func TestNoTmuxExecInServerPackage(t *testing.T) {
	// Positive control: the scanner must catch a direct tmux exec, or an empty
	// result below proves nothing.
	controlSrc := "package x\nimport \"os/exec\"\nfunc f() { exec.Command(\"tmux\", \"ls\"); exec.CommandContext(nil, \"tmux\"); exec.Command(\"rex\", \"ls\"); exec.CommandContext(nil, \"rex\"); exec.Command(\"rexx\") }\n"
	controlFset := token.NewFileSet()
	controlFile, err := parser.ParseFile(controlFset, "control.go", controlSrc, 0)
	if err != nil {
		t.Fatalf("failed to parse control snippet: %v", err)
	}
	if hits := findTmuxExecCalls(controlFset, controlFile); len(hits) != 4 {
		t.Fatalf("scanner did not catch exactly the control snippet's four tmux and rex execs: got %v", hits)
	}

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("failed to read package dir: %v", err)
	}
	fset := token.NewFileSet()
	scanned := 0
	var violations []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(".", name), nil, 0)
		if err != nil {
			t.Fatalf("failed to parse %s: %v", name, err)
		}
		scanned++
		violations = append(violations, findTmuxExecCalls(fset, file)...)
	}
	if scanned == 0 {
		t.Fatal("scanned no source files; the guard is not looking at the package")
	}
	for _, v := range violations {
		t.Errorf("direct tmux or rex exec in internal/server (route it through s.terminal): %s", v)
	}
}

// TestSendKeysUsesPaneExistsNotPoolMembership checks that send-keys asks the
// backend whether the pane exists rather than whether it sits in the pool
// session: a backend that moves attached windows out of the pool would
// otherwise report every attached mission as stale.
func TestSendKeysUsesPaneExistsNotPoolMembership(t *testing.T) {
	srv := newIdleTimeoutTestServer(t)
	fake := terminal.NewFake()
	srv.terminal = fake

	mission, err := srv.db.CreateMission("", nil)
	if err != nil {
		t.Fatalf("failed to create mission: %v", err)
	}
	paneID, err := fake.CreatePoolWindow(mission.ShortID, "cmd")
	if err != nil {
		t.Fatalf("failed to create pool window: %v", err)
	}
	if err := srv.db.SetTmuxPane(mission.ID, paneID); err != nil {
		t.Fatalf("failed to set tmux pane: %v", err)
	}

	req := httptest.NewRequest("POST", "/missions/"+mission.ID+"/send-keys", strings.NewReader(`{"keys":["Enter"]}`))
	req.SetPathValue("id", mission.ID)
	if err := srv.handleSendKeys(httptest.NewRecorder(), req); err != nil {
		t.Fatalf("send-keys failed on a live pane: %v", err)
	}
	if got := fake.Keys[paneID]; len(got) != 1 || got[0] != "Enter" {
		t.Errorf("expected Enter sent to pane %s, got %v", paneID, got)
	}
}

// TestSendKeysUnsupportedKeyIs400 checks that a backend refusing a key it
// cannot send is reported as the caller's mistake, not a server failure.
func TestSendKeysUnsupportedKeyIs400(t *testing.T) {
	srv := newIdleTimeoutTestServer(t)
	fake := terminal.NewFake()
	fake.Err = map[string]error{"SendKeys": fmt.Errorf("%w: %q", terminal.ErrUnsupportedKey, "C-'")}
	srv.terminal = fake

	mission, err := srv.db.CreateMission("", nil)
	if err != nil {
		t.Fatalf("failed to create mission: %v", err)
	}
	paneID, err := fake.CreatePoolWindow(mission.ShortID, "cmd")
	if err != nil {
		t.Fatalf("failed to create pool window: %v", err)
	}
	if err := srv.db.SetTmuxPane(mission.ID, paneID); err != nil {
		t.Fatalf("failed to set tmux pane: %v", err)
	}

	req := httptest.NewRequest("POST", "/missions/"+mission.ID+"/send-keys", strings.NewReader(`{"keys":["C-'"]}`))
	req.SetPathValue("id", mission.ID)
	err = srv.handleSendKeys(httptest.NewRecorder(), req)
	if err == nil {
		t.Fatal("expected an error")
	}
	if got := httpStatusFromError(err); got != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 (err: %v)", got, err)
	}
	if !strings.Contains(err.Error(), "C-'") {
		t.Errorf("error %q does not name the key", err.Error())
	}
}

// TestReloadErrorLeavesPaneIDUnchanged checks that when stopping the wrapper
// fails during reload, the error is returned wrapped and the stored pane ID
// is not touched.
func TestReloadErrorLeavesPaneIDUnchanged(t *testing.T) {
	srv := newIdleTimeoutTestServer(t)
	fake := terminal.NewFake()
	fake.RespawnNewID = "block:new"
	srv.terminal = fake

	mission, err := srv.db.CreateMission("", nil)
	if err != nil {
		t.Fatalf("failed to create mission: %v", err)
	}
	if err := srv.db.SetTmuxPane(mission.ID, "42"); err != nil {
		t.Fatalf("failed to set tmux pane: %v", err)
	}
	// A PID file that does not parse makes stopWrapper fail.
	if err := os.MkdirAll(config.GetMissionDirpath(srv.agencDirpath, mission.ID), 0o755); err != nil {
		t.Fatalf("failed to create mission dir: %v", err)
	}
	if err := os.WriteFile(config.GetMissionPIDFilepath(srv.agencDirpath, mission.ID), []byte("not-a-pid"), 0o644); err != nil {
		t.Fatalf("failed to write pid file: %v", err)
	}

	err = srv.reloadMissionInPlace(mission, "42", "")
	if err == nil || !strings.Contains(err.Error(), "failed to stop wrapper") {
		t.Fatalf("expected a 'failed to stop wrapper' error, got %v", err)
	}
	if fake.Respawned["42"] != 0 {
		t.Errorf("pane respawned despite stop failure")
	}
	after, err := srv.db.GetMission(mission.ID)
	if err != nil || after == nil {
		t.Fatalf("failed to re-read mission: %v", err)
	}
	if after.TmuxPane == nil || *after.TmuxPane != "42" {
		t.Errorf("stored pane ID changed to %v, want 42", after.TmuxPane)
	}
}

// TestRequiredCallerSessionEmptyWithoutErrorIsWorded checks that a backend
// which reports an empty session with no error yields a readable message,
// not one ending in "<nil>".
func TestRequiredCallerSessionEmptyWithoutErrorIsWorded(t *testing.T) {
	srv := newIdleTimeoutTestServer(t)
	fake := terminal.NewFake()
	fake.PoolName = "" // a pool pane then reports session "" with no error
	srv.terminal = fake
	paneID, err := fake.CreatePoolWindow("m", "true")
	if err != nil {
		t.Fatal(err)
	}
	_, err = srv.resolveRequiredCallerSession("", paneID)
	if err == nil {
		t.Fatal("expected an error for an empty session")
	}
	if strings.Contains(err.Error(), "<nil>") {
		t.Errorf("error mentions <nil>: %q", err.Error())
	}
	if !strings.Contains(err.Error(), paneID) {
		t.Errorf("error does not name the pane: %q", err.Error())
	}
}

func newPasteTestMission(t *testing.T, srv *Server, fake terminal.Backend) (missionID, paneID string) {
	t.Helper()
	mission, err := srv.db.CreateMission("", nil)
	if err != nil {
		t.Fatalf("failed to create mission: %v", err)
	}
	paneID, err = fake.CreatePoolWindow(mission.ShortID, "cmd")
	if err != nil {
		t.Fatalf("failed to create pool window: %v", err)
	}
	if err := srv.db.SetTmuxPane(mission.ID, paneID); err != nil {
		t.Fatalf("failed to set tmux pane: %v", err)
	}
	return mission.ID, paneID
}

func pasteRequest(id, body string) *http.Request {
	req := httptest.NewRequest("POST", "/missions/"+id+"/paste", strings.NewReader(body))
	req.SetPathValue("id", id)
	return req
}

func TestPasteEndpointNotPasterIs501(t *testing.T) {
	srv := newIdleTimeoutTestServer(t)
	fake := terminal.NewFake() // the plain Fake has no Paste method
	srv.terminal = fake
	id, _ := newPasteTestMission(t, srv, fake)

	err := srv.handlePaste(httptest.NewRecorder(), pasteRequest(id, `{"text":"hi"}`))
	if err == nil {
		t.Fatal("expected an error")
	}
	if got := httpStatusFromError(err); got != http.StatusNotImplemented {
		t.Errorf("status = %d, want 501 (err: %v)", got, err)
	}
}

func TestPasteEndpointRexPastesToMissionPane(t *testing.T) {
	srv := newIdleTimeoutTestServer(t)
	fake := terminal.NewFakePaster()
	srv.terminal = fake
	id, paneID := newPasteTestMission(t, srv, fake)

	text := "line one\n\"quoted\" --flag"
	body, _ := json.Marshal(map[string]string{"text": text})
	if err := srv.handlePaste(httptest.NewRecorder(), pasteRequest(id, string(body))); err != nil {
		t.Fatalf("paste failed: %v", err)
	}
	if got := fake.Pasted[paneID]; len(got) != 1 || got[0] != text {
		t.Errorf("pasted to %s = %q, want exactly %q", paneID, got, text)
	}
}

func TestPasteEndpointRejections(t *testing.T) {
	srv := newIdleTimeoutTestServer(t)
	fake := terminal.NewFakePaster()
	srv.terminal = fake
	id, _ := newPasteTestMission(t, srv, fake)

	cases := []struct {
		name, id, body string
		want           int
	}{
		{"unknown mission", "no-such-mission", `{"text":"hi"}`, http.StatusNotFound},
		{"empty text", id, `{"text":""}`, http.StatusBadRequest},
		{"bad json", id, `{`, http.StatusBadRequest},
		{"over the cap", id, `{"text":"` + strings.Repeat("a", maxPasteBodyBytes) + `"}`, http.StatusRequestEntityTooLarge},
	}
	for _, c := range cases {
		err := srv.handlePaste(httptest.NewRecorder(), pasteRequest(c.id, c.body))
		if err == nil {
			t.Errorf("%s: expected an error", c.name)
			continue
		}
		if got := httpStatusFromError(err); got != c.want {
			t.Errorf("%s: status = %d, want %d (err: %v)", c.name, got, c.want, err)
		}
	}
	if len(fake.Pasted) != 0 {
		t.Errorf("a rejected request pasted: %v", fake.Pasted)
	}
}
