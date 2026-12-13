package server

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/database"
	"github.com/odyssey/agenc/internal/terminal"
)

// stubWrapper serves a mission's wrapper /status endpoint with a state the
// test can change, and counts the requests it receives.
type stubWrapper struct {
	state    atomic.Value // string
	requests atomic.Int64
}

func (w *stubWrapper) setState(state string) { w.state.Store(state) }

// startStubWrapper makes a mission look like it has a live wrapper: the test
// process's own PID goes in the PID file (it is always running), and a unix
// socket serves /status. The server must come from newIdleTimeoutTestServer,
// whose short /tmp root keeps the socket path under the unix socket cap.
func startStubWrapper(t *testing.T, s *Server, missionID, claudeState string) *stubWrapper {
	t.Helper()

	stub := &stubWrapper{}
	stub.setState(claudeState)

	missionDirpath := config.GetMissionDirpath(s.agencDirpath, missionID)
	if err := os.MkdirAll(missionDirpath, 0o755); err != nil {
		t.Fatalf("failed to create mission dir: %v", err)
	}
	pidFilepath := config.GetMissionPIDFilepath(s.agencDirpath, missionID)
	if err := os.WriteFile(pidFilepath, []byte(strconv.Itoa(os.Getpid())), 0o644); err != nil {
		t.Fatalf("failed to write pid file: %v", err)
	}

	socketFilepath := config.GetMissionSocketFilepath(s.agencDirpath, missionID)
	listener, err := net.Listen("unix", socketFilepath)
	if err != nil {
		t.Fatalf("failed to listen on wrapper socket %q (%d bytes): %v", socketFilepath, len(socketFilepath), err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/status", func(w http.ResponseWriter, _ *http.Request) {
		stub.requests.Add(1)
		_ = json.NewEncoder(w).Encode(wrapperStatusResponse{ClaudeState: stub.state.Load().(string)})
	})
	server := &http.Server{Handler: mux}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })

	return stub
}

// newTitleTestMission creates a blank mission (no repo, so its repo emoji is
// 🦀) with a registered pane, on a server whose fake backend reports
// carriesStatus.
func newTitleTestMission(t *testing.T, carriesStatus bool) (*Server, *terminal.Fake, *database.Mission, string) {
	t.Helper()
	s := newIdleTimeoutTestServer(t)
	fake := s.terminal.(*terminal.Fake)
	fake.CarriesStatus = carriesStatus

	mission, err := s.db.CreateMission("", nil)
	if err != nil {
		t.Fatalf("CreateMission failed: %v", err)
	}
	const paneID = "7"
	if err := s.db.SetTmuxPane(mission.ID, paneID); err != nil {
		t.Fatalf("SetTmuxPane failed: %v", err)
	}
	return s, fake, mission, paneID
}

func TestStatusEmojiVocabulary(t *testing.T) {
	tests := []struct {
		state string
		want  string
	}{
		{"needs_attention", "🔴"},
		{"busy", "🟡"},
		{"quota_blocked", "🟡"},
		{"idle", "🟢"},
		{"", ""},
		{"something_new", ""},
	}
	for _, tt := range tests {
		if got := statusEmoji(tt.state); got != tt.want {
			t.Errorf("statusEmoji(%q) = %q, want %q", tt.state, got, tt.want)
		}
	}
}

// TestComposeWindowTitleWithoutStatusIsUnchanged is the tmux golden: with no
// status, the composed title is exactly the string applyTmuxTitle built before
// status existed.
func TestComposeWindowTitleWithoutStatusIsUnchanged(t *testing.T) {
	titles := []string{
		"short",
		strings.Repeat("a", 30),
		strings.Repeat("b", 31),
		"  spaced   out\ttitle  ",
		strings.Repeat("c", 60),
	}
	for _, emoji := range []string{"", "🦀"} {
		for _, title := range titles {
			want := truncateTitle(prependEmoji(emoji, title), maxTmuxWindowTitleLen)
			if got := composeWindowTitle(emoji, title, ""); got != want {
				t.Errorf("composeWindowTitle(%q, %q, \"\") = %q, want %q", emoji, title, got, want)
			}
		}
	}
}

func TestComposeWindowTitleKeepsStatusOnLongTitles(t *testing.T) {
	got := composeWindowTitle("", strings.Repeat("x", 60), "🔴")
	if !strings.HasPrefix(got, "🔴  ") {
		t.Errorf("composeWindowTitle = %q, want prefix %q", got, "🔴  ")
	}
	if n := utf8.RuneCountInString(got); n != 33 {
		t.Errorf("composeWindowTitle has %d runes, want 33: %q", n, got)
	}
}

func TestReconcileTitleTmuxNeverQueriesWrapper(t *testing.T) {
	s, fake, mission, paneID := newTitleTestMission(t, false)
	stub := startStubWrapper(t, s, mission.ID, "needs_attention")

	s.reconcileTmuxWindowTitle(mission.ID)

	want := truncateTitle(prependEmoji("🦀", mission.ShortID), maxTmuxWindowTitleLen)
	if got := fake.Titles[paneID]; got != want {
		t.Errorf("SetTitle got %q, want %q", got, want)
	}
	if n := stub.requests.Load(); n != 0 {
		t.Errorf("wrapper saw %d requests under tmux, want 0", n)
	}
}

func TestReconcileTitleRexComposesStatusRepoEmojiAndTitle(t *testing.T) {
	s, fake, mission, paneID := newTitleTestMission(t, true)
	startStubWrapper(t, s, mission.ID, "needs_attention")

	s.reconcileTmuxWindowTitle(mission.ID)

	// truncateTitle collapses the repo emoji's two-space join to one, exactly
	// as tmux titles do today; only the status join keeps two spaces.
	want := "🔴  🦀 " + mission.ShortID
	if got := fake.Titles[paneID]; got != want {
		t.Errorf("SetTitle got %q, want %q", got, want)
	}
}

func TestReconcileTitleRexNoWrapperHasNoStatus(t *testing.T) {
	s, fake, mission, paneID := newTitleTestMission(t, true)

	s.reconcileTmuxWindowTitle(mission.ID)

	want := "🦀 " + mission.ShortID
	if got := fake.Titles[paneID]; got != want {
		t.Errorf("SetTitle got %q, want %q", got, want)
	}
}

// TestReconcileTitleUsesLiveStateUnderConcurrency runs two reconciles of one
// mission at once. The per-mission lock must serialise them (the fake backend
// is not safe for concurrent use, so -race catches a missing lock), and each
// must read the live state, so the last title always carries 🔴.
func TestReconcileTitleUsesLiveStateUnderConcurrency(t *testing.T) {
	s, fake, mission, paneID := newTitleTestMission(t, true)
	stub := startStubWrapper(t, s, mission.ID, "busy")

	s.reconcileTmuxWindowTitle(mission.ID)
	if got := fake.Titles[paneID]; !strings.HasPrefix(got, "🟡  ") {
		t.Fatalf("initial title = %q, want 🟡 prefix", got)
	}

	stub.setState("needs_attention")
	for i := 0; i < 50; i++ {
		var wg sync.WaitGroup
		for j := 0; j < 2; j++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				s.reconcileTmuxWindowTitle(mission.ID)
			}()
		}
		wg.Wait()
		if got := fake.Titles[paneID]; !strings.HasPrefix(got, "🔴  ") {
			t.Fatalf("iteration %d: title = %q, want 🔴 prefix", i, got)
		}
	}
}

// A wrapper that is running but whose status read fails (socket not
// listening, timeout) must not cost the tab its emoji: the reconcile leaves
// the existing title alone rather than renaming it without status.
func TestReconcileTitleRexLiveWrapperFailedReadKeepsTitle(t *testing.T) {
	s, fake, mission, paneID := newTitleTestMission(t, true)
	// The PID file names this test process, which is running, but nothing
	// listens on the wrapper socket, so the status read fails.
	if err := os.MkdirAll(config.GetMissionDirpath(s.agencDirpath, mission.ID), 0o755); err != nil {
		t.Fatalf("failed to create mission dir: %v", err)
	}
	pidFilepath := config.GetMissionPIDFilepath(s.agencDirpath, mission.ID)
	if err := os.WriteFile(pidFilepath, []byte(strconv.Itoa(os.Getpid())), 0o644); err != nil {
		t.Fatalf("failed to write pid file: %v", err)
	}
	existing := "🔴  🦀 " + mission.ShortID
	fake.Titles[paneID] = existing

	s.reconcileTmuxWindowTitle(mission.ID)

	if got := fake.Titles[paneID]; got != existing {
		t.Errorf("title = %q after a failed status read, want it left as %q", got, existing)
	}
}

// A title body that itself carries a status emoji would make the tab show two
// statuses, one of them false. Under Rex the status emoji are stripped from
// the body; the composed title carries exactly the live one.
func TestReconcileTitleRexStripsStatusEmojiFromBody(t *testing.T) {
	s, fake, mission, paneID := newTitleTestMission(t, true)
	startStubWrapper(t, s, mission.ID, "idle")
	session, err := s.db.CreateSession(mission.ID, "sess-spoof")
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}
	if err := s.db.UpdateSessionAgencCustomTitle(session.ID, "🔴 urgent 🟡 fix 🟢"); err != nil {
		t.Fatalf("UpdateSessionAgencCustomTitle failed: %v", err)
	}

	s.reconcileTmuxWindowTitle(mission.ID)

	want := "🟢  🦀 urgent fix"
	if got := fake.Titles[paneID]; got != want {
		t.Errorf("SetTitle got %q, want %q", got, want)
	}
}

// Under tmux the title body is untouched, status emoji included, so tmux
// titles stay byte-identical.
func TestReconcileTitleTmuxKeepsStatusEmojiInBody(t *testing.T) {
	s, fake, mission, paneID := newTitleTestMission(t, false)
	session, err := s.db.CreateSession(mission.ID, "sess-tmux")
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}
	if err := s.db.UpdateSessionAgencCustomTitle(session.ID, "🔴 urgent"); err != nil {
		t.Fatalf("UpdateSessionAgencCustomTitle failed: %v", err)
	}

	s.reconcileTmuxWindowTitle(mission.ID)

	want := truncateTitle(prependEmoji("🦀", "🔴 urgent"), maxTmuxWindowTitleLen)
	if got := fake.Titles[paneID]; got != want {
		t.Errorf("SetTitle got %q, want %q", got, want)
	}
}
