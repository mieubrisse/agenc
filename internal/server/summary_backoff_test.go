package server

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"strings"
	"testing"
	"time"
)

// fakeClock is a settable clock for the summary backoff.
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time          { return c.t }
func (c *fakeClock) advance(d time.Duration) { c.t = c.t.Add(d) }

// TestSummaryBackoffSchedule pins the waits: 1m, 2m, 4m ... capped at 1h,
// and giving up on the 8th consecutive failure.
func TestSummaryBackoffSchedule(t *testing.T) {
	clock := &fakeClock{t: time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)}
	b := &summaryBackoff{now: clock.now}
	const id = "sess-1"

	if !b.allow(id) {
		t.Fatal("a session with no failures must be allowed")
	}

	wantWaits := []time.Duration{
		1 * time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute,
		16 * time.Minute, 32 * time.Minute, 60 * time.Minute,
	}
	for i, wait := range wantWaits {
		if gaveUp := b.recordFailure(id); gaveUp {
			t.Fatalf("failure %d gave up, want a wait of %v", i+1, wait)
		}
		clock.advance(wait - time.Second)
		if b.allow(id) {
			t.Fatalf("after failure %d, allowed %v early", i+1, time.Second)
		}
		clock.advance(time.Second)
		if !b.allow(id) {
			t.Fatalf("after failure %d, not allowed once %v had passed", i+1, wait)
		}
	}

	if gaveUp := b.recordFailure(id); !gaveUp {
		t.Fatal("the 8th consecutive failure must give up")
	}
	clock.advance(100 * time.Hour)
	if b.allow(id) {
		t.Fatal("a session given up on must stay skipped until restart")
	}
}

// TestSummaryBackoffSuccessClears pins that a session that recovers is not
// starved: a success clears its entry.
func TestSummaryBackoffSuccessClears(t *testing.T) {
	clock := &fakeClock{t: time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)}
	b := &summaryBackoff{now: clock.now}
	const id = "sess-1"

	for i := 0; i < 5; i++ {
		b.recordFailure(id)
	}
	b.recordSuccess(id)
	if !b.allow(id) {
		t.Fatal("a success must clear the backoff")
	}
	// The count restarts too: the next failure waits 1m, not 32m.
	b.recordFailure(id)
	clock.advance(time.Minute)
	if !b.allow(id) {
		t.Fatal("after a success the schedule must restart at 1m")
	}
}

// TestSummaryBackoffIsPerSession pins that one failing session does not hold
// back another.
func TestSummaryBackoffIsPerSession(t *testing.T) {
	clock := &fakeClock{t: time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)}
	b := &summaryBackoff{now: clock.now}
	b.recordFailure("bad")
	if b.allow("bad") {
		t.Fatal("the failing session must wait")
	}
	if !b.allow("good") {
		t.Fatal("another session must not be held back")
	}
}

// autoSummaryBackoffFixture is a server with one session ready to summarize,
// a fake clock on its backoff, and a captured log.
func autoSummaryBackoffFixture(t *testing.T) (*Server, *fakeClock, *bytes.Buffer, string) {
	t.Helper()
	s := newAutoSummaryTestServer(t)
	var logBuf bytes.Buffer
	s.logger = log.New(&logBuf, "", 0)
	clock := &fakeClock{t: time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)}
	s.summaryBackoff.now = clock.now

	mission, err := s.db.CreateMission("github.com/owner/repo", nil)
	if err != nil {
		t.Fatalf("CreateMission failed: %v", err)
	}
	sess, err := s.db.CreateSession(mission.ID, "sess-backoff")
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}
	content := `{"type":"user","message":{"role":"user","content":"hello"}}` + "\n"
	jsonlPath := writeSessionJSONL(t, s.agencDirpath, mission.ID, sess.ID, content)
	info, err := os.Stat(jsonlPath)
	if err != nil {
		t.Fatalf("stat JSONL failed: %v", err)
	}
	if err := s.db.UpdateKnownFileSize(sess.ID, info.Size()); err != nil {
		t.Fatalf("UpdateKnownFileSize failed: %v", err)
	}
	return s, clock, &logBuf, sess.ID
}

// TestRunAutoSummaryCycle_BacksOffAFailingSession pins the cycle's use of the
// backoff: a failed session is not retried on the next cycle, is retried once
// its wait has passed, and after 8 failures is skipped with one log line.
func TestRunAutoSummaryCycle_BacksOffAFailingSession(t *testing.T) {
	s, clock, logBuf, _ := autoSummaryBackoffFixture(t)

	calls := 0
	failing := func(_ context.Context, _, _ string, _ int) (string, error) {
		calls++
		return "", errors.New("simulated haiku failure")
	}

	s.runAutoSummaryCycleWith(context.Background(), failing)
	if calls != 1 {
		t.Fatalf("calls = %d after the first cycle, want 1", calls)
	}
	s.runAutoSummaryCycleWith(context.Background(), failing)
	if calls != 1 {
		t.Fatalf("calls = %d, want the failed session skipped inside its 1m wait", calls)
	}
	clock.advance(time.Minute)
	s.runAutoSummaryCycleWith(context.Background(), failing)
	if calls != 2 {
		t.Fatalf("calls = %d, want a retry once the wait passed", calls)
	}

	// Drive it to the give-up limit, running a cycle every 3s of fake time
	// across 4 hours so any premature retry would show up as an extra call.
	for i := 0; i < 4*60*20; i++ {
		clock.advance(3 * time.Second)
		s.runAutoSummaryCycleWith(context.Background(), failing)
	}
	if calls != summaryBackoffMaxFailures {
		t.Fatalf("calls = %d, want exactly %d attempts before giving up", calls, summaryBackoffMaxFailures)
	}
	if got := strings.Count(logBuf.String(), "giving up"); got != 1 {
		t.Errorf("give-up log lines = %d, want exactly 1; log:\n%s", got, logBuf.String())
	}
}

// TestRunAutoSummaryCycle_SuccessClearsBackoff pins that a session which
// recovers is summarized and its backoff entry removed.
func TestRunAutoSummaryCycle_SuccessClearsBackoff(t *testing.T) {
	s, clock, _, sessID := autoSummaryBackoffFixture(t)

	s.runAutoSummaryCycleWith(context.Background(), func(_ context.Context, _, _ string, _ int) (string, error) {
		return "", errors.New("simulated haiku failure")
	})
	clock.advance(time.Minute)
	s.runAutoSummaryCycleWith(context.Background(), func(_ context.Context, _, _ string, _ int) (string, error) {
		return "Greet World", nil
	})

	got, err := s.db.GetSession(sessID)
	if err != nil {
		t.Fatalf("GetSession failed: %v", err)
	}
	if got.AutoSummary != "Greet World" {
		t.Fatalf("AutoSummary = %q, want the recovered summary", got.AutoSummary)
	}
	s.summaryBackoff.mu.Lock()
	_, present := s.summaryBackoff.entries[sessID]
	s.summaryBackoff.mu.Unlock()
	if present {
		t.Error("a success must clear the session's backoff entry")
	}
}
