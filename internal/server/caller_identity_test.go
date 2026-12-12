package server

import (
	"errors"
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
