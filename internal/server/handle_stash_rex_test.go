package server

import (
	"bytes"
	"errors"
	"fmt"
	"log"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/database"
	"github.com/odyssey/agenc/internal/terminal"
)

// stashRecorder wraps the fake backend and records the session-moving calls
// with their arguments, in order, so a test can assert on the sequence a stash
// push or pop performs. SetTitle calls are deliberately not recorded: pop
// reconciles titles, and under Rex those carry a status emoji, so tests assert
// on the session moves, not on title strings.
type stashRecorder struct {
	*terminal.Fake
	mu     sync.Mutex
	events []string
	// onDestroy runs inside DestroyWindow, so a test can observe what had
	// already happened when the window was destroyed.
	onDestroy func()
}

func (r *stashRecorder) record(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, fmt.Sprintf(format, args...))
}

func (r *stashRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.events...)
}

func (r *stashRecorder) EnsureSession(name string) error {
	r.record("EnsureSession(%s)", name)
	return r.Fake.EnsureSession(name)
}

func (r *stashRecorder) ShowWindow(paneID, session string, focus bool) error {
	r.record("ShowWindow(%s,%s,%v)", paneID, session, focus)
	return r.Fake.ShowWindow(paneID, session, focus)
}

func (r *stashRecorder) HideWindow(paneID, session string) error {
	r.record("HideWindow(%s,%s)", paneID, session)
	return r.Fake.HideWindow(paneID, session)
}

func (r *stashRecorder) DestroyWindow(paneID string) error {
	if r.onDestroy != nil {
		r.onDestroy()
	}
	r.record("DestroyWindow(%s)", paneID)
	return r.Fake.DestroyWindow(paneID)
}

// lockedBuffer is a log sink safe for the push goroutines to write to.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// newStashRexServer returns a test server whose backend is a recorder over a
// fake that stands in for Rex (CarriesStatus true, so titles carry a status).
func newStashRexServer(t *testing.T) (*Server, *stashRecorder, *lockedBuffer) {
	t.Helper()
	srv := newIdleTimeoutTestServer(t)
	fake := terminal.NewFake()
	fake.CarriesStatus = true
	rec := &stashRecorder{Fake: fake}
	srv.terminal = rec
	logs := &lockedBuffer{}
	srv.logger = log.New(logs, "", 0)
	return srv, rec, logs
}

// waitForStashIdle waits for the background stop goroutine of a push to finish.
func waitForStashIdle(t *testing.T, srv *Server) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for srv.stashInProgress.Load() {
		if time.Now().After(deadline) {
			t.Fatal("stash push did not finish stopping missions within 5s")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// pushOneRunningMission stashes one running mission shown in the given session
// and returns the stash file, the mission and its original block ID.
func pushOneRunningMission(t *testing.T, srv *Server, rec *stashRecorder, session string) (*StashFile, *database.Mission, string, <-chan struct{}) {
	t.Helper()
	mission, err := srv.db.CreateMission("", nil)
	if err != nil {
		t.Fatalf("failed to create mission: %v", err)
	}
	block, err := rec.Fake.CreatePoolWindow(mission.ShortID, "cmd")
	if err != nil {
		t.Fatalf("failed to create pool window: %v", err)
	}
	if err := rec.Fake.ShowWindow(block, session, false); err != nil {
		t.Fatalf("failed to show window: %v", err)
	}
	if err := srv.db.SetTmuxPane(mission.ID, block); err != nil {
		t.Fatalf("failed to set pane: %v", err)
	}
	exited := startFakeWrapper(t, srv, mission.ID, "idle")
	rec.events = nil

	rec.onDestroy = func() {
		select {
		case <-exited:
			rec.record("WrapperStopped")
		default:
			rec.record("WrapperStillRunning")
		}
	}

	req := httptest.NewRequest("POST", "/stash/push", strings.NewReader(`{"force":true}`))
	if err := srv.handlePushStash(httptest.NewRecorder(), req); err != nil {
		t.Fatalf("push failed: %v", err)
	}
	waitForStashIdle(t, srv)

	entries, err := os.ReadDir(config.GetStashDirpath(srv.agencDirpath))
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected one stash file, got %v (err %v)", entries, err)
	}
	stashFile, err := readStashFile(filepath.Join(config.GetStashDirpath(srv.agencDirpath), entries[0].Name()))
	if err != nil {
		t.Fatalf("failed to read stash file: %v", err)
	}
	return stashFile, mission, block, exited
}

func TestPushStashRexRecordsSessionLabel(t *testing.T) {
	srv, rec, _ := newStashRexServer(t)
	stashFile, mission, _, _ := pushOneRunningMission(t, srv, rec, "agenc-work")

	want := []StashMission{{MissionID: mission.ID, LinkedSessions: []string{"agenc-work"}}}
	if !reflect.DeepEqual(stashFile.Missions, want) {
		t.Errorf("stash missions = %+v, want %+v", stashFile.Missions, want)
	}
}

func TestPushStashRexHidesThenStops(t *testing.T) {
	srv, rec, _ := newStashRexServer(t)
	_, _, block, exited := pushOneRunningMission(t, srv, rec, "agenc-work")

	want := []string{
		fmt.Sprintf("HideWindow(%s,agenc-work)", block),
		"WrapperStopped",
		fmt.Sprintf("DestroyWindow(%s)", block),
	}
	if got := rec.snapshot(); !reflect.DeepEqual(got, want) {
		t.Errorf("call order = %v, want %v", got, want)
	}
	select {
	case <-exited:
	default:
		t.Error("wrapper process was not stopped")
	}
}

// writeStash writes a stash file holding the given missions and returns its ID.
func writeStash(t *testing.T, srv *Server, missions []StashMission) string {
	t.Helper()
	stashID := "2026-12-12T10-00-00"
	if err := writeStashFile(srv.agencDirpath, stashID, &StashFile{CreatedAt: time.Now().UTC(), Missions: missions}); err != nil {
		t.Fatalf("failed to write stash: %v", err)
	}
	return stashID
}

func popStash(t *testing.T, srv *Server, stashID string) (int, *httptest.ResponseRecorder, error) {
	t.Helper()
	req := httptest.NewRequest("POST", "/stash/pop", strings.NewReader(fmt.Sprintf(`{"stash_id":%q}`, stashID)))
	rr := httptest.NewRecorder()
	err := srv.handlePopStash(rr, req)
	return rr.Code, rr, err
}

// popOneMission stashes a fresh mission into the given sessions, pops it, and
// returns the recorded events, the mission and the response.
func popOneMission(t *testing.T, srv *Server, rec *stashRecorder, sessions []string) (*database.Mission, *httptest.ResponseRecorder) {
	t.Helper()
	mission, err := srv.db.CreateMission("", nil)
	if err != nil {
		t.Fatalf("failed to create mission: %v", err)
	}
	stashID := writeStash(t, srv, []StashMission{{MissionID: mission.ID, LinkedSessions: sessions}})
	rec.events = nil
	_, rr, err := popStash(t, srv, stashID)
	if err != nil {
		t.Fatalf("pop failed: %v", err)
	}
	return mission, rr
}

func TestPopStashRexRestoresIntoLabelledSession(t *testing.T) {
	srv, rec, _ := newStashRexServer(t)
	mission, rr := popOneMission(t, srv, rec, []string{"agenc-work"})

	fresh, err := srv.db.GetMission(mission.ID)
	if err != nil || fresh == nil || fresh.TmuxPane == nil {
		t.Fatalf("mission has no new pane after pop: %v %v", fresh, err)
	}
	want := []string{
		"EnsureSession(agenc-work)",
		fmt.Sprintf("ShowWindow(%s,agenc-work,false)", *fresh.TmuxPane),
	}
	if got := rec.snapshot(); !reflect.DeepEqual(got, want) {
		t.Errorf("call order = %v, want %v", got, want)
	}
	if !strings.Contains(rr.Body.String(), `"missions_restored":1`) {
		t.Errorf("response = %s, want one mission restored", rr.Body.String())
	}
	if _, ok := rec.Fake.Titles[*fresh.TmuxPane]; !ok {
		t.Error("title was not reconciled for the restored mission")
	}
}

func TestPopStashRexIntoUnlabelledSessionByID(t *testing.T) {
	// The Rex backend's EnsureSession creating nothing for an ID is pinned by
	// internal/rex TestEnsureSessionNeverCreatesIDShapedName; here the server
	// must hand the recorded ID to ShowWindow unchanged.
	srv, rec, _ := newStashRexServer(t)
	mission, _ := popOneMission(t, srv, rec, []string{"session:abc123"})

	fresh, _ := srv.db.GetMission(mission.ID)
	want := []string{
		"EnsureSession(session:abc123)",
		fmt.Sprintf("ShowWindow(%s,session:abc123,false)", *fresh.TmuxPane),
	}
	if got := rec.snapshot(); !reflect.DeepEqual(got, want) {
		t.Errorf("call order = %v, want %v", got, want)
	}
}

// TestPopStashCrossBackendCreatesLabelledSession documents the tmux-to-Rex
// hand-over: a stash written under tmux records tmux session names, and popping
// it on Rex creates a Rex session labelled with that name.
func TestPopStashCrossBackendCreatesLabelledSession(t *testing.T) {
	srv, rec, _ := newStashRexServer(t)
	mission, _ := popOneMission(t, srv, rec, []string{"main"})

	fresh, _ := srv.db.GetMission(mission.ID)
	want := []string{
		"EnsureSession(main)",
		fmt.Sprintf("ShowWindow(%s,main,false)", *fresh.TmuxPane),
	}
	if got := rec.snapshot(); !reflect.DeepEqual(got, want) {
		t.Errorf("call order = %v, want %v", got, want)
	}
}

func TestPopStashRexNotRunningKeepsStash(t *testing.T) {
	srv, rec, _ := newStashRexServer(t)
	mission, err := srv.db.CreateMission("", nil)
	if err != nil {
		t.Fatalf("failed to create mission: %v", err)
	}
	stashID := writeStash(t, srv, []StashMission{{MissionID: mission.ID, LinkedSessions: []string{"agenc-work"}}})
	rec.Fake.Err["RequireRunning"] = errors.New("rex daemon is not running")

	_, _, err = popStash(t, srv, stashID)
	var httpErr *httpError
	if !errors.As(err, &httpErr) {
		t.Fatalf("expected an httpError, got %v", err)
	}
	if httpErr.status != 503 {
		t.Errorf("status = %d, want 503", httpErr.status)
	}
	if !strings.Contains(httpErr.message, "rex daemon is not running") {
		t.Errorf("message %q does not carry the backend error", httpErr.message)
	}
	if strings.Contains(strings.ToLower(httpErr.message), "tmux") {
		t.Errorf("message %q names tmux under the Rex backend", httpErr.message)
	}
	if _, err := os.Stat(filepath.Join(config.GetStashDirpath(srv.agencDirpath), stashID+".json")); err != nil {
		t.Errorf("stash file was not kept: %v", err)
	}
}

// TestPopStashCountsMissionLeftInPool pins a decision: when ShowWindow fails,
// the mission is still counted as restored. Its wrapper is running and the
// pane is alive in the pool session, which the phone lists, so it is reachable.
// The log line must say which session could not be reached.
func TestPopStashCountsMissionLeftInPool(t *testing.T) {
	srv, rec, logs := newStashRexServer(t)
	rec.Fake.Err["ShowWindow"] = errors.New("session gone")
	mission, rr := popOneMission(t, srv, rec, []string{"agenc-work"})

	if !strings.Contains(rr.Body.String(), `"missions_restored":1`) {
		t.Errorf("response = %s, want the mission counted as restored", rr.Body.String())
	}
	fresh, _ := srv.db.GetMission(mission.ID)
	if fresh.TmuxPane == nil || !rec.Fake.PaneExists(*fresh.TmuxPane) {
		t.Errorf("mission pane is not alive in the pool after the failed show")
	}
	if !strings.Contains(logs.String(), "session agenc-work") {
		t.Errorf("log does not name the unreachable session:\n%s", logs.String())
	}
}
