package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/odyssey/agenc/internal/terminal"
)

// TestListMissionsShownWithPaneFiltersToCallerSession pins that the server, not
// the CLI, decides which missions the caller's session shows: the session of
// the calling block is resolved through the backend, and only missions whose
// pane that session shows are returned.
func TestListMissionsShownWithPaneFiltersToCallerSession(t *testing.T) {
	srv := newIdleTimeoutTestServer(t)
	fake := terminal.NewFake()
	srv.terminal = fake

	shownID, shownPane := newPasteTestMission(t, srv, fake)
	otherID, otherPane := newPasteTestMission(t, srv, fake)
	_, _ = newPasteTestMission(t, srv, fake) // pool-only: shown nowhere
	callerID, callerPane := newPasteTestMission(t, srv, fake)

	for pane, session := range map[string]string{shownPane: "alpha", callerPane: "alpha", otherPane: "beta"} {
		if err := fake.ShowWindow(pane, session, false); err != nil {
			t.Fatalf("ShowWindow: %v", err)
		}
	}

	req := httptest.NewRequest("GET", "/missions?shown_with_pane="+callerPane, nil)
	rr := httptest.NewRecorder()
	if err := srv.handleListMissions(rr, req); err != nil {
		t.Fatalf("handleListMissions: %v", err)
	}
	var got []MissionResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	ids := map[string]bool{}
	for _, m := range got {
		ids[m.ID] = true
	}
	if len(got) != 2 || !ids[shownID] || !ids[callerID] || ids[otherID] {
		t.Errorf("got %d missions %v, want exactly the two shown in alpha (%s, %s)", len(got), ids, shownID, callerID)
	}
}

func TestListMissionsShownWithPaneUnresolvableIs400(t *testing.T) {
	srv := newIdleTimeoutTestServer(t)
	srv.terminal = terminal.NewFake()

	req := httptest.NewRequest("GET", "/missions?shown_with_pane=%25999", nil)
	err := srv.handleListMissions(httptest.NewRecorder(), req)
	if err == nil {
		t.Fatal("expected an error for an unresolvable pane")
	}
	if got := httpStatusFromError(err); got != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 (err: %v)", got, err)
	}
}

// emptySessionBackend stands in for a backend (tmux does this for a pane it
// cannot find) that reports no error but also no session name.
type emptySessionBackend struct{ *terminal.Fake }

func (emptySessionBackend) SessionOfPane(string) (string, error) { return "", nil }

func TestListMissionsShownWithPaneEmptySessionIs400(t *testing.T) {
	srv := newIdleTimeoutTestServer(t)
	srv.terminal = emptySessionBackend{terminal.NewFake()}

	req := httptest.NewRequest("GET", "/missions?shown_with_pane=%407", nil)
	err := srv.handleListMissions(httptest.NewRecorder(), req)
	if got := httpStatusFromError(err); err == nil || got != http.StatusBadRequest {
		t.Errorf("err = %v, status = %d, want a 400", err, got)
	}
}

// listShownWithFailedQuery lists the missions shown with a calling pane in
// session "alpha" while the backend's LinkedSessions fails with queryErr.
func listShownWithFailedQuery(t *testing.T, queryErr error) (*httptest.ResponseRecorder, error) {
	t.Helper()
	srv := newIdleTimeoutTestServer(t)
	fake := terminal.NewFake()
	srv.terminal = fake
	_, callerPane := newPasteTestMission(t, srv, fake)
	if err := fake.ShowWindow(callerPane, "alpha", false); err != nil {
		t.Fatalf("ShowWindow: %v", err)
	}
	fake.Err["LinkedSessions"] = queryErr

	req := httptest.NewRequest("GET", "/missions?shown_with_pane="+callerPane, nil)
	rr := httptest.NewRecorder()
	return rr, srv.handleListMissions(rr, req)
}

// TestListMissionsShownWithPaneReportsAFailedQuery checks that when a live
// terminal cannot say which sessions show which missions, the list fails with
// the reason instead of coming back empty, which reads as "nothing is shown".
func TestListMissionsShownWithPaneReportsAFailedQuery(t *testing.T) {
	rr, err := listShownWithFailedQuery(t, errors.New("query failed"))
	if err == nil {
		t.Fatalf("expected an error, got body %q", rr.Body.String())
	}
	if got := httpStatusFromError(err); got != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", got)
	}
	for _, want := range []string{"could not ask the terminal", "query failed"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message %q does not contain %q", err, want)
		}
	}
}

// TestListMissionsShownWithPaneNoTerminalServerIsEmpty checks that no running
// terminal server still means an empty list: no session can show anything.
func TestListMissionsShownWithPaneNoTerminalServerIsEmpty(t *testing.T) {
	rr, err := listShownWithFailedQuery(t, fmt.Errorf("%w: no socket", terminal.ErrNoServer))
	if err != nil {
		t.Fatalf("expected an empty list, got %v", err)
	}
	var got []MissionResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("got %d missions, want none", len(got))
	}
}
