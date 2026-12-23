package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/database"
	"github.com/odyssey/agenc/internal/terminal"
)

// setUpAttachableMission creates a mission whose pool window exists in the
// fake and whose wrapper looks alive, so attach links without respawning.
func setUpAttachableMission(t *testing.T, srv *Server, fake *terminal.Fake) (missionID, paneID string) {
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
	if err := os.MkdirAll(config.GetMissionDirpath(srv.agencDirpath, mission.ID), 0o755); err != nil {
		t.Fatalf("failed to create mission dir: %v", err)
	}
	if err := os.WriteFile(config.GetMissionPIDFilepath(srv.agencDirpath, mission.ID), []byte(strconv.Itoa(os.Getpid())), 0o644); err != nil {
		t.Fatalf("failed to write pid file: %v", err)
	}
	return mission.ID, paneID
}

// TestAttachResolvesSessionFromCallingPane checks the Rex path: the CLI has no
// session name, only the block it runs in, and the server asks the backend
// which session shows that block.
func TestAttachResolvesSessionFromCallingPane(t *testing.T) {
	srv := newIdleTimeoutTestServer(t)
	fake := terminal.NewFake()
	srv.terminal = fake

	missionID, paneID := setUpAttachableMission(t, srv, fake)

	callerPane, err := fake.CreatePoolWindow("caller", "sh")
	if err != nil {
		t.Fatalf("failed to create caller pane: %v", err)
	}
	if err := fake.ShowWindow(callerPane, "cockpit", false); err != nil {
		t.Fatalf("failed to show caller pane: %v", err)
	}

	body := `{"tmux_session":"","calling_pane":"` + callerPane + `"}`
	req := httptest.NewRequest("POST", "/missions/"+missionID+"/attach", strings.NewReader(body))
	req.SetPathValue("id", missionID)
	if err := srv.handleAttachMission(httptest.NewRecorder(), req); err != nil {
		t.Fatalf("attach failed: %v", err)
	}

	if !fake.PaneInSession(paneID, "cockpit") {
		t.Errorf("expected mission pane %s shown in the caller's session 'cockpit'; calls: %v", paneID, fake.Calls)
	}
}

// TestAttachRequiresSessionOrPane checks that a request naming neither the
// session nor the calling pane is rejected as a bad request.
func TestAttachRequiresSessionOrPane(t *testing.T) {
	srv := newIdleTimeoutTestServer(t)
	fake := terminal.NewFake()
	srv.terminal = fake
	missionID, _ := setUpAttachableMission(t, srv, fake)

	req := httptest.NewRequest("POST", "/missions/"+missionID+"/attach", strings.NewReader(`{}`))
	req.SetPathValue("id", missionID)
	err := srv.handleAttachMission(httptest.NewRecorder(), req)
	var he *httpError
	if !errors.As(err, &he) || he.status != http.StatusBadRequest {
		t.Fatalf("expected a 400, got %v", err)
	}
	if !strings.Contains(he.message, "tmux_session or calling_pane is required") {
		t.Errorf("unexpected message: %q", he.message)
	}
}

// TestAttachUnresolvableCallingPaneIsBadRequest checks that a calling pane the
// backend cannot place in any session fails the request rather than linking
// the window somewhere arbitrary.
func TestAttachUnresolvableCallingPaneIsBadRequest(t *testing.T) {
	srv := newIdleTimeoutTestServer(t)
	fake := terminal.NewFake()
	srv.terminal = fake
	missionID, _ := setUpAttachableMission(t, srv, fake)

	req := httptest.NewRequest("POST", "/missions/"+missionID+"/attach", strings.NewReader(`{"calling_pane":"block:gone"}`))
	req.SetPathValue("id", missionID)
	err := srv.handleAttachMission(httptest.NewRecorder(), req)
	var he *httpError
	if !errors.As(err, &he) || he.status != http.StatusBadRequest {
		t.Fatalf("expected a 400, got %v", err)
	}
}

// TestDetachResolvesSessionFromCallingPane is the detach mirror of the attach
// test: the window leaves the session that shows the calling pane.
func TestDetachResolvesSessionFromCallingPane(t *testing.T) {
	srv := newIdleTimeoutTestServer(t)
	fake := terminal.NewFake()
	srv.terminal = fake
	missionID, paneID := setUpAttachableMission(t, srv, fake)
	if err := fake.ShowWindow(paneID, "cockpit", false); err != nil {
		t.Fatal(err)
	}
	if err := fake.ShowWindow(paneID, "other", false); err != nil {
		t.Fatal(err)
	}
	callerPane, _ := fake.CreatePoolWindow("caller", "sh")
	if err := fake.ShowWindow(callerPane, "cockpit", false); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("POST", "/missions/"+missionID+"/detach", strings.NewReader(`{"calling_pane":"`+callerPane+`"}`))
	req.SetPathValue("id", missionID)
	if err := srv.handleDetachMission(httptest.NewRecorder(), req); err != nil {
		t.Fatalf("detach failed: %v", err)
	}
	if fake.PaneInSession(paneID, "cockpit") {
		t.Error("expected the window to leave the caller's session 'cockpit'")
	}
	if !fake.PaneInSession(paneID, "other") {
		t.Error("expected the window to stay in 'other', which the caller is not in")
	}
}

// TestDetachFromInsidePoolSaysWhy checks that a detach asked for from the pool
// session itself is refused with a reason: the window is already where detach
// would put it, so succeeding silently looks like a dead key.
func TestDetachFromInsidePoolSaysWhy(t *testing.T) {
	srv := newIdleTimeoutTestServer(t)
	fake := terminal.NewFake()
	srv.terminal = fake
	missionID, paneID := setUpAttachableMission(t, srv, fake)

	req := httptest.NewRequest("POST", "/missions/"+missionID+"/detach", strings.NewReader(`{"calling_pane":"`+paneID+`"}`))
	req.SetPathValue("id", missionID)
	err := srv.handleDetachMission(httptest.NewRecorder(), req)
	var he *httpError
	if !errors.As(err, &he) || he.status != http.StatusConflict {
		t.Fatalf("expected a 409, got %v", err)
	}
	if !strings.Contains(he.message, "already in the pool session 'pool'") {
		t.Errorf("message does not say why: %q", he.message)
	}
}

// TestDetachOfPoolOnlyMissionFromAnotherSessionSucceeds checks that detach
// stays idempotent for a caller outside the pool.
func TestDetachOfPoolOnlyMissionFromAnotherSessionSucceeds(t *testing.T) {
	srv := newIdleTimeoutTestServer(t)
	fake := terminal.NewFake()
	srv.terminal = fake
	missionID, _ := setUpAttachableMission(t, srv, fake)

	req := httptest.NewRequest("POST", "/missions/"+missionID+"/detach", strings.NewReader(`{"tmux_session":"cockpit"}`))
	req.SetPathValue("id", missionID)
	if err := srv.handleDetachMission(httptest.NewRecorder(), req); err != nil {
		t.Fatalf("expected a no-op success, got %v", err)
	}
}

// detachWithFailedQuery detaches a mission shown in the caller's own session
// "cockpit" while the backend's LinkedSessions fails with queryErr.
func detachWithFailedQuery(t *testing.T, queryErr error) (*httptest.ResponseRecorder, error) {
	t.Helper()
	srv := newIdleTimeoutTestServer(t)
	fake := terminal.NewFake()
	srv.terminal = fake
	missionID, paneID := setUpAttachableMission(t, srv, fake)
	if err := fake.ShowWindow(paneID, "cockpit", true); err != nil {
		t.Fatalf("failed to show the window: %v", err)
	}
	fake.Err["LinkedSessions"] = queryErr

	req := httptest.NewRequest("POST", "/missions/"+missionID+"/detach", strings.NewReader(`{"tmux_session":"cockpit"}`))
	req.SetPathValue("id", missionID)
	rec := httptest.NewRecorder()
	return rec, srv.handleDetachMission(rec, req)
}

// TestDetachReportsAFailedQuery checks that when a live terminal cannot say
// which sessions show the window, detach fails with the reason instead of
// claiming a success that moved nothing. It must not tell the caller, whose own
// session shows the window, that this session is the pool.
func TestDetachReportsAFailedQuery(t *testing.T) {
	rec, err := detachWithFailedQuery(t, errors.New("query failed"))
	var he *httpError
	if !errors.As(err, &he) || he.status != http.StatusInternalServerError {
		t.Fatalf("expected a 500, got %v (body %q)", err, rec.Body.String())
	}
	if !strings.Contains(he.message, "could not ask the terminal") || !strings.Contains(he.message, "query failed") {
		t.Errorf("message does not say why: %q", he.message)
	}
	if strings.Contains(he.message, "pool") {
		t.Errorf("message names the pool: %q", he.message)
	}
}

// TestDetachWithNoTerminalServerSucceeds checks that detach stays a silent
// success when no terminal server is running: no session can show the window.
func TestDetachWithNoTerminalServerSucceeds(t *testing.T) {
	rec, err := detachWithFailedQuery(t, fmt.Errorf("%w: no socket", terminal.ErrNoServer))
	if err != nil {
		t.Fatalf("expected a no-op success, got %v", err)
	}
	if !strings.Contains(rec.Body.String(), `"detached"`) {
		t.Errorf("unexpected response: %q", rec.Body.String())
	}
}

func TestDetachRequiresSessionOrPane(t *testing.T) {
	srv := newIdleTimeoutTestServer(t)
	fake := terminal.NewFake()
	srv.terminal = fake
	missionID, _ := setUpAttachableMission(t, srv, fake)

	req := httptest.NewRequest("POST", "/missions/"+missionID+"/detach", strings.NewReader(`{}`))
	req.SetPathValue("id", missionID)
	err := srv.handleDetachMission(httptest.NewRecorder(), req)
	var he *httpError
	if !errors.As(err, &he) || he.status != http.StatusBadRequest {
		t.Fatalf("expected a 400, got %v", err)
	}
}

// TestCreateLinkSessionsFromCallingPane checks the create path: with no
// session name, the link target is the session showing the calling pane.
func TestCreateLinkSessionsFromCallingPane(t *testing.T) {
	srv := newIdleTimeoutTestServer(t)
	fake := terminal.NewFake()
	srv.terminal = fake
	callerPane, _ := fake.CreatePoolWindow("caller", "sh")
	if err := fake.ShowWindow(callerPane, "cockpit", false); err != nil {
		t.Fatal(err)
	}

	req := CreateMissionRequest{CallingPane: callerPane}
	srv.resolveCreateCallerSession(&req)
	if req.TmuxSession != "cockpit" {
		t.Fatalf("expected TmuxSession 'cockpit', got %q", req.TmuxSession)
	}
	if got := srv.resolveLinkSessions(req); len(got) != 1 || got[0] != "cockpit" {
		t.Errorf("expected link sessions [cockpit], got %v", got)
	}

	// An unresolvable pane degrades to pool-only, as every other create
	// resolution failure does.
	bad := CreateMissionRequest{CallingPane: "block:gone"}
	srv.resolveCreateCallerSession(&bad)
	if bad.TmuxSession != "" {
		t.Errorf("expected empty TmuxSession for an unresolvable pane, got %q", bad.TmuxSession)
	}

	// A session name, when sent, wins: the tmux path is untouched.
	both := CreateMissionRequest{TmuxSession: "named", CallingPane: callerPane}
	srv.resolveCreateCallerSession(&both)
	if both.TmuxSession != "named" {
		t.Errorf("expected the sent session to win, got %q", both.TmuxSession)
	}
}

// TestNewServerSelectsRexBackend checks that terminalBackend in config.yml
// picks the backend at server construction, and that tmux is the default and
// the fallback for an unreadable or unknown value.
func TestNewServerSelectsRexBackend(t *testing.T) {
	tests := []struct {
		name   string
		config string // empty means no config.yml at all
		want   string
	}{
		{name: "no config file", config: "", want: "tmux"},
		{name: "key absent", config: "claudeArgs: []\n", want: "tmux"},
		{name: "tmux", config: "terminalBackend: tmux\n", want: "tmux"},
		{name: "rex", config: "terminalBackend: rex\n", want: "rex"},
		{name: "unknown falls back", config: "terminalBackend: screen\n", want: "tmux"},
		{name: "not YAML falls back", config: "terminalBackend: [rex\n  : {\n", want: "tmux"},
		// An error elsewhere in config.yml must not change the backend: a Rex
		// user falling back to tmux would have every Rex pane cleared by
		// startup pane reconciliation.
		{name: "rex despite an invalid cron", config: "terminalBackend: rex\ncrons:\n  bad:\n    schedule: \"*/15 * * * *\"\n    prompt: hi\n", want: "rex"},
		{name: "rex despite an invalid repoConfig key", config: "repoConfig:\n  not-canonical: {}\nterminalBackend: rex\n", want: "rex"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if tt.config != "" {
				if err := os.MkdirAll(filepath.Join(dir, config.ConfigDirname), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(config.GetConfigFilepath(dir), []byte(tt.config), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			srv := NewServer(dir, filepath.Join(dir, "server.sock"), log.New(os.Stderr, "", 0))
			if got := srv.terminal.Name(); got != tt.want {
				t.Errorf("expected backend %q, got %q", tt.want, got)
			}
		})
	}
}

// TestCreateMissionHandlerShowsWindowInCallingPaneSession drives the create
// handler end to end against the Fake: a request with calling_pane and no
// tmux_session must show the new mission's window in the session the Fake
// reports for that pane.
func TestCreateMissionHandlerShowsWindowInCallingPaneSession(t *testing.T) {
	srv := newIdleTimeoutTestServer(t)
	fake := terminal.NewFake()
	srv.terminal = fake
	callerPane, err := fake.CreatePoolWindow("caller", "sh")
	if err != nil {
		t.Fatal(err)
	}
	if err := fake.ShowWindow(callerPane, "cockpit", false); err != nil {
		t.Fatal(err)
	}

	body := `{"calling_pane":"` + callerPane + `","no_focus":true}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/missions", strings.NewReader(body))
	if err := srv.handleCreateMission(rec, req); err != nil {
		t.Fatalf("create failed: %v", err)
	}

	missions, err := srv.db.ListMissions(database.ListMissionsParams{IncludeArchived: true})
	if err != nil || len(missions) != 1 {
		t.Fatalf("expected one mission, got %d (err %v)", len(missions), err)
	}
	m := missions[0]
	if m.TmuxPane == nil || *m.TmuxPane == "" {
		t.Fatalf("created mission has no pane; calls: %v", fake.Calls)
	}
	if !fake.PaneInSession(*m.TmuxPane, "cockpit") {
		t.Errorf("expected the new mission's window %s shown in 'cockpit'; calls: %v", *m.TmuxPane, fake.Calls)
	}
}

// createWithCallerPane runs the create handler against a Fake whose calling
// pane is shown in "cockpit" and returns the decoded response.
func createWithCallerPane(t *testing.T, fake *terminal.Fake, body func(callerPane string) string) MissionResponse {
	t.Helper()
	return createWithCallerPaneAfterSetup(t, fake, body, nil)
}

// createWithCallerPaneAfterSetup is createWithCallerPane with a hook that runs
// once the caller pane is shown in its session and before the create request,
// so a test can inject Fake errors that must not hit the setup itself.
func createWithCallerPaneAfterSetup(t *testing.T, fake *terminal.Fake, body func(callerPane string) string, afterSetup func()) MissionResponse {
	t.Helper()
	srv := newIdleTimeoutTestServer(t)
	srv.terminal = fake
	callerPane, err := fake.CreatePoolWindow("caller", "sh")
	if err != nil {
		t.Fatal(err)
	}
	if err := fake.ShowWindow(callerPane, "cockpit", false); err != nil {
		t.Fatal(err)
	}
	if afterSetup != nil {
		afterSetup()
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/missions", strings.NewReader(body(callerPane)))
	if err := srv.handleCreateMission(rec, req); err != nil {
		t.Fatalf("create failed: %v", err)
	}
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d", rec.Code)
	}
	var resp MissionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestCreateMission_ReportsTerminalLocation(t *testing.T) {
	fake := terminal.NewFake()
	fake.LocationSessionID = "session:s1"
	fake.LocationWindowID = "window:w1"
	fake.LocationTabIndex = 4
	resp := createWithCallerPane(t, fake, func(p string) string {
		return `{"calling_pane":"` + p + `","no_focus":true}`
	})
	if resp.TerminalSessionID != "session:s1" || resp.TerminalWindowID != "window:w1" || resp.TerminalTabIndex != 4 {
		t.Errorf("got location %q/%q tab %d", resp.TerminalSessionID, resp.TerminalWindowID, resp.TerminalTabIndex)
	}
	if resp.TmuxPane == nil || *resp.TmuxPane == "" {
		t.Fatalf("expected tmux_pane in the response")
	}
	if fake.LocationAskedPane != *resp.TmuxPane {
		t.Errorf("WindowLocation asked about pane %q, want the new mission's pane %q", fake.LocationAskedPane, *resp.TmuxPane)
	}
	if resp.NotShown {
		t.Error("the window is shown but not_shown was true")
	}
}

func TestCreateMission_ShowWindowFailureHasNoTerminalLocation(t *testing.T) {
	fake := terminal.NewFake()
	fake.LocationSessionID = "session:s1"
	fake.LocationWindowID = "window:w1"
	resp := createWithCallerPaneAfterSetup(t, fake, func(p string) string {
		return `{"calling_pane":"` + p + `","no_focus":true}`
	}, func() { fake.Err["ShowWindow"] = errors.New("show failed") })
	if resp.TerminalSessionID != "" || resp.TerminalWindowID != "" {
		t.Errorf("window stayed in the pool but location %q/%q was reported", resp.TerminalSessionID, resp.TerminalWindowID)
	}
	if !resp.NotShown {
		t.Error("window stayed in the pool but not_shown was false")
	}
}

func TestCreateMission_HeadlessHasNoTerminalLocation(t *testing.T) {
	fake := terminal.NewFake()
	fake.LocationSessionID = "session:s1"
	fake.LocationWindowID = "window:w1"
	resp := createWithCallerPane(t, fake, func(p string) string {
		return `{"calling_pane":"` + p + `","headless":true}`
	})
	if resp.TerminalSessionID != "" || resp.TerminalWindowID != "" {
		t.Errorf("headless create reported location %q/%q", resp.TerminalSessionID, resp.TerminalWindowID)
	}
	if resp.NotShown {
		t.Error("a headless create asks for no session, so not_shown must be false")
	}
}

// A calling pane the backend cannot place leaves the mission in the pool, and
// the response must say so.
func TestCreateMission_UnplaceableCallerIsNotShown(t *testing.T) {
	fake := terminal.NewFake()
	resp := createWithCallerPaneAfterSetup(t, fake, func(p string) string {
		return `{"calling_pane":"` + p + `","no_focus":true}`
	}, func() { fake.Err["SessionOfPane"] = errors.New("not found") })
	if !resp.NotShown {
		t.Error("the caller's session could not be resolved but not_shown was false")
	}
}

func TestCreateMission_LocationErrorLeavesFieldsEmpty(t *testing.T) {
	fake := terminal.NewFake()
	fake.LocationSessionID = "session:s1"
	fake.LocationWindowID = "window:w1"
	fake.Err["WindowLocation"] = errors.New("boom")
	resp := createWithCallerPane(t, fake, func(p string) string {
		return `{"calling_pane":"` + p + `","no_focus":true}`
	})
	if resp.TerminalSessionID != "" || resp.TerminalWindowID != "" {
		t.Errorf("expected empty location after error, got %q/%q", resp.TerminalSessionID, resp.TerminalWindowID)
	}
}

// attachWithCallerPane attaches a fresh attachable mission on behalf of a
// calling pane shown in "cockpit". afterSetup runs just before the request,
// so a test can inject Fake errors or pre-link the window. It returns the
// recorder, the mission's pane and the handler's error.
func attachWithCallerPane(t *testing.T, fake *terminal.Fake, afterSetup func(missionPane string)) (*httptest.ResponseRecorder, string, error) {
	t.Helper()
	srv := newIdleTimeoutTestServer(t)
	srv.terminal = fake
	missionID, paneID := setUpAttachableMission(t, srv, fake)
	callerPane, err := fake.CreatePoolWindow("caller", "sh")
	if err != nil {
		t.Fatal(err)
	}
	if err := fake.ShowWindow(callerPane, "cockpit", false); err != nil {
		t.Fatal(err)
	}
	if afterSetup != nil {
		afterSetup(paneID)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/missions/"+missionID+"/attach", strings.NewReader(`{"calling_pane":"`+callerPane+`"}`))
	req.SetPathValue("id", missionID)
	err = srv.handleAttachMission(rec, req)
	return rec, paneID, err
}

func decodeAttachResponse(t *testing.T, rec *httptest.ResponseRecorder) AttachResponse {
	t.Helper()
	var resp AttachResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid attach response %q: %v", rec.Body.String(), err)
	}
	return resp
}

func TestAttachMission_ReportsTerminalLocation(t *testing.T) {
	fake := terminal.NewFake()
	fake.LocationSessionID = "session:s1"
	fake.LocationWindowID = "window:w1"
	fake.LocationTabIndex = 4
	rec, paneID, err := attachWithCallerPane(t, fake, nil)
	if err != nil {
		t.Fatalf("attach failed: %v", err)
	}
	resp := decodeAttachResponse(t, rec)
	if resp.Status != "attached" {
		t.Errorf("status = %q, want attached", resp.Status)
	}
	if resp.TerminalSessionID != "session:s1" || resp.TerminalWindowID != "window:w1" || resp.TerminalTabIndex != 4 {
		t.Errorf("got location %q/%q tab %d", resp.TerminalSessionID, resp.TerminalWindowID, resp.TerminalTabIndex)
	}
	if fake.LocationAskedPane != paneID {
		t.Errorf("WindowLocation asked about pane %q, want the mission's pane %q", fake.LocationAskedPane, paneID)
	}
}

// An attach of a mission already shown in the caller's session is a no-op,
// but the caller still needs the location to switch to it.
func TestAttachMission_AlreadyInSessionStillReportsLocation(t *testing.T) {
	fake := terminal.NewFake()
	fake.LocationSessionID = "session:s1"
	fake.LocationWindowID = "window:w1"
	rec, _, err := attachWithCallerPane(t, fake, func(missionPane string) {
		if err := fake.ShowWindow(missionPane, "cockpit", false); err != nil {
			t.Fatal(err)
		}
	})
	if err != nil {
		t.Fatalf("attach failed: %v", err)
	}
	resp := decodeAttachResponse(t, rec)
	if resp.TerminalSessionID != "session:s1" || resp.TerminalWindowID != "window:w1" {
		t.Errorf("got location %q/%q", resp.TerminalSessionID, resp.TerminalWindowID)
	}
}

// When the window cannot be shown, attach fails as it always has, and no
// location reaches the caller.
func TestAttachMission_ShowWindowFailureHasNoTerminalLocation(t *testing.T) {
	fake := terminal.NewFake()
	fake.LocationSessionID = "session:s1"
	fake.LocationWindowID = "window:w1"
	rec, _, err := attachWithCallerPane(t, fake, func(string) {
		fake.Err["ShowWindow"] = errors.New("show failed")
	})
	if err == nil {
		t.Fatal("expected the attach to fail")
	}
	// The error goes to the client through the handler wrapper, so the
	// handler itself must have written nothing: no location, and no success
	// body ahead of the error.
	if rec.Body.Len() != 0 {
		t.Errorf("a failed attach wrote a body: %q", rec.Body.String())
	}
}

func TestAttachMission_LocationErrorLeavesFieldsEmpty(t *testing.T) {
	fake := terminal.NewFake()
	fake.LocationSessionID = "session:s1"
	fake.LocationWindowID = "window:w1"
	fake.Err["WindowLocation"] = errors.New("boom")
	rec, _, err := attachWithCallerPane(t, fake, nil)
	if err != nil {
		t.Fatalf("attach failed: %v", err)
	}
	if strings.Contains(rec.Body.String(), "terminal_") {
		t.Errorf("expected no location fields after a lookup error, got %q", rec.Body.String())
	}
}
