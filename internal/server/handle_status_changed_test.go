package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/odyssey/agenc/internal/terminal"
)

// gatedFake wraps the Fake so a test can read it while a reconcile goroutine
// writes it (the Fake itself is not safe for concurrent use), and can hold
// SetTitle open until release is closed.
type gatedFake struct {
	*terminal.Fake
	mu      sync.Mutex
	gate    chan struct{} // when non-nil, SetTitle waits for it to close
	entered chan struct{} // closed on the first SetTitle entry
	once    sync.Once
}

func newGatedFake(base *terminal.Fake, gated bool) *gatedFake {
	g := &gatedFake{Fake: base, entered: make(chan struct{})}
	if gated {
		g.gate = make(chan struct{})
	}
	return g
}

func (g *gatedFake) SetTitle(paneID, title string) (bool, error) {
	g.once.Do(func() { close(g.entered) })
	if g.gate != nil {
		<-g.gate
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.Fake.SetTitle(paneID, title)
}

func (g *gatedFake) title(paneID string) (string, int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, c := range g.Fake.Calls {
		if c == "SetTitle" {
			n++
		}
	}
	return g.Fake.Titles[paneID], n
}

func (g *gatedFake) callCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.Fake.Calls)
}

func postStatusChanged(s *Server, id, body string) (*httptest.ResponseRecorder, error) {
	req := httptest.NewRequest("POST", "/missions/"+id+"/status-changed", strings.NewReader(body))
	req.SetPathValue("id", id)
	rec := httptest.NewRecorder()
	err := s.handleStatusChanged(rec, req)
	return rec, err
}

func TestStatusChangedUnknownMissionIs404(t *testing.T) {
	s := newIdleTimeoutTestServer(t)
	_, err := postStatusChanged(s, "no-such-mission", "")
	httpErr, ok := err.(*httpError)
	if !ok || httpErr.status != http.StatusNotFound {
		t.Fatalf("err = %#v, want 404 httpError", err)
	}
}

func TestStatusChangedTmuxDoesNothing(t *testing.T) {
	s, fake, mission, _ := newTitleTestMission(t, false)
	g := newGatedFake(fake, false)
	s.terminal = g
	startStubWrapper(t, s, mission.ID, "busy")

	rec, err := postStatusChanged(s, mission.ID, "")
	if err != nil || rec.Code != http.StatusNoContent {
		t.Fatalf("got code=%d err=%v, want 204", rec.Code, err)
	}
	time.Sleep(200 * time.Millisecond)
	if n := g.callCount(); n != 0 {
		t.Errorf("fake recorded %d calls under tmux, want 0: %v", n, fake.Calls)
	}
}

func TestStatusChangedRexReconciles(t *testing.T) {
	s, fake, mission, paneID := newTitleTestMission(t, true)
	g := newGatedFake(fake, false)
	s.terminal = g
	startStubWrapper(t, s, mission.ID, "needs_attention")

	rec, err := postStatusChanged(s, mission.ID, "")
	if err != nil || rec.Code != http.StatusNoContent {
		t.Fatalf("got code=%d err=%v, want 204", rec.Code, err)
	}
	want := "🔴  🦀 " + mission.ShortID
	deadline := time.Now().Add(3 * time.Second)
	for {
		title, n := g.title(paneID)
		if n == 1 && title == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("SetTitle calls=%d title=%q, want exactly 1 call with %q", n, title, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestStatusChangedIgnoresBody(t *testing.T) {
	s, fake, mission, paneID := newTitleTestMission(t, true)
	g := newGatedFake(fake, false)
	s.terminal = g
	startStubWrapper(t, s, mission.ID, "idle")

	rec, err := postStatusChanged(s, mission.ID, `{"title":"--evil"}`)
	if err != nil || rec.Code != http.StatusNoContent {
		t.Fatalf("got code=%d err=%v, want 204", rec.Code, err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		title, n := g.title(paneID)
		if n >= 1 {
			if want := "🟢  🦀 " + mission.ShortID; title != want || strings.Contains(title, "evil") {
				t.Fatalf("title = %q, want %q", title, want)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("reconcile never applied a title")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestStatusChangedReturnsBeforeReconcile pins the no-wait-cycle rule: the
// wrapper may notify while holding its stateMu, and the reconcile queries the
// wrapper's /status, which needs that lock. The handler must therefore answer
// before any reconcile work, which only a goroutine guarantees. SetTitle is
// held open here, so an inline reconcile would never return.
func TestStatusChangedReturnsBeforeReconcile(t *testing.T) {
	s, fake, mission, _ := newTitleTestMission(t, true)
	g := newGatedFake(fake, true)
	s.terminal = g
	startStubWrapper(t, s, mission.ID, "busy")

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec, _ := postStatusChanged(s, mission.ID, "")
		done <- rec
	}()

	select {
	case rec := <-done:
		if rec.Code != http.StatusNoContent {
			t.Fatalf("code = %d, want 204", rec.Code)
		}
	case <-time.After(2 * time.Second):
		close(g.gate)
		t.Fatal("handler did not return while SetTitle was blocked: reconcile ran inline")
	}

	// The reconcile did start, and is still blocked.
	select {
	case <-g.entered:
	case <-time.After(3 * time.Second):
		close(g.gate)
		t.Fatal("reconcile never reached SetTitle")
	}
	close(g.gate)
}
