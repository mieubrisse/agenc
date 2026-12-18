package server

import (
	"sync"
	"time"
)

const (
	// summaryBackoffBase is the wait after a session's first summarizer
	// failure. Each further consecutive failure doubles it.
	summaryBackoffBase = time.Minute

	// summaryBackoffMax caps the wait between attempts.
	summaryBackoffMax = time.Hour

	// summaryBackoffMaxFailures is the number of consecutive failures after
	// which the auto-summarizer stops trying a session until the server
	// restarts.
	summaryBackoffMaxFailures = 8
)

type summaryBackoffEntry struct {
	failures    int
	nextAttempt time.Time
}

// summaryBackoff tracks, per session, the auto-summarizer's consecutive
// failures and when it may try again, so a session that keeps failing is not
// retried every cycle. It lives in memory only: a server restart forgets it,
// which gives every session fresh attempts. Its zero value is ready to use;
// now is the clock, nil meaning time.Now, and tests replace it.
type summaryBackoff struct {
	mu      sync.Mutex
	entries map[string]*summaryBackoffEntry
	now     func() time.Time
}

func (b *summaryBackoff) clock() time.Time {
	if b.now == nil {
		return time.Now()
	}
	return b.now()
}

// allow reports whether the session may be summarized now: it has no
// failures recorded, or its wait has passed and it has not been given up on.
func (b *summaryBackoff) allow(sessionID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	entry, ok := b.entries[sessionID]
	if !ok {
		return true
	}
	if entry.failures >= summaryBackoffMaxFailures {
		return false
	}
	return !b.clock().Before(entry.nextAttempt)
}

// recordFailure counts one more consecutive failure for the session and sets
// its next attempt. It returns true exactly once per session: on the failure
// that reaches summaryBackoffMaxFailures, so the caller logs the give-up once.
func (b *summaryBackoff) recordFailure(sessionID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.entries == nil {
		b.entries = make(map[string]*summaryBackoffEntry)
	}
	entry, ok := b.entries[sessionID]
	if !ok {
		entry = &summaryBackoffEntry{}
		b.entries[sessionID] = entry
	}
	entry.failures++
	if entry.failures >= summaryBackoffMaxFailures {
		return entry.failures == summaryBackoffMaxFailures
	}
	wait := summaryBackoffMax
	if shift := entry.failures - 1; shift < 7 { // 1m<<6 = 64m, already past the cap
		if w := summaryBackoffBase << shift; w < summaryBackoffMax {
			wait = w
		}
	}
	entry.nextAttempt = b.clock().Add(wait)
	return false
}

// recordSuccess clears the session's entry, so a session that recovers starts
// the schedule afresh if it ever fails again.
func (b *summaryBackoff) recordSuccess(sessionID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.entries, sessionID)
}
