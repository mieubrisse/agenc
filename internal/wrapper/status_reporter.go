package wrapper

import (
	"context"
	"log/slog"
	"strings"
	"sync"

	"github.com/odyssey/agenc/internal/server"
)

// statusReporter tells the server each time the wrapper's Claude state
// changes, so a backend whose window titles carry status (Rex) can refresh
// them. The notification carries no state: the server reads the live state
// back from the wrapper's /status, which keeps the wrapper the single source
// of truth and makes out-of-order delivery harmless.
//
// Report is called from handleClaudeUpdate with stateMu held, and the server's
// reconcile reads /status under that same lock, so Report never blocks and
// never does I/O: it records the latest state and wakes the one sender
// goroutine (Run). That goroutine sends in order and coalesces whatever piled
// up while a send was in flight into a single send. A Report that repeats the
// latest state marks nothing dirty, so a PostToolUse storm makes one send. A
// failed send stays pending until the next heartbeat calls RetryIfPending.
//
// Pending work is tracked as "dirty since the last send started", not as
// "latest differs from delivered". The server answers a notify and then
// reconciles asynchronously from the live state, so it can display a state
// this reporter never delivered: an A, B, A sequence during an in-flight send
// of A would compare equal to delivered and be skipped, leaving the title on
// B. Every real change therefore gets a send whose reconcile starts after it.
//
// A nil *statusReporter is a valid no-op, which is what a tmux or headless
// wrapper gets (see newStatusReporterForPane).
type statusReporter struct {
	notify func() error
	logger *slog.Logger

	// wake has capacity 1 and is written without blocking, so any number of
	// Reports between two sends collapse into one wake-up.
	wake chan struct{}

	mu sync.Mutex
	// latest is the most recent state passed to Report; hasReported is false
	// until the first Report.
	latest      string
	hasReported bool
	// dirty is true when a Report changed latest after the most recent send
	// started.
	dirty bool
	// delivered is the last state the server acknowledged.
	delivered string
	// failed is true when the most recent send returned an error other than
	// a 404.
	failed bool
	// loggedNotFound is true once a 404 has been logged, so it is logged once.
	loggedNotFound bool
}

// newStatusReporterForPane returns a reporter only for a wrapper running in a
// Rex block (paneID "block:<uuid>"), and nil otherwise. tmux titles carry no
// status, so a tmux or headless wrapper has nothing to report.
func newStatusReporterForPane(paneID string, notify func() error, logger *slog.Logger) *statusReporter {
	if !strings.HasPrefix(paneID, rexBlockIDPrefix) {
		return nil
	}
	return newStatusReporter(notify, logger)
}

// rexBlockIDPrefix starts every Rex block ID, the pane ID a wrapper under Rex
// reports (see paneIDFromEnv).
const rexBlockIDPrefix = "block:"

func newStatusReporter(notify func() error, logger *slog.Logger) *statusReporter {
	return &statusReporter{
		notify: notify,
		logger: logger,
		wake:   make(chan struct{}, 1),
	}
}

// Report records state as the wrapper's current Claude state and wakes the
// sender. Safe to call with stateMu held.
//
// A state equal to the latest one marks nothing dirty, so repeats cost no
// send. A change marks the reporter dirty even when it returns to the last
// delivered state, because the server may have displayed an intermediate
// state in between (see the type comment).
func (r *statusReporter) Report(state string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if !r.hasReported || state != r.latest {
		r.dirty = true
	}
	r.latest = state
	r.hasReported = true
	r.mu.Unlock()
	r.signal()
}

// RetryIfPending re-sends after a failed send. Called on every heartbeat tick,
// so a transition lost while the server was restarting reaches it once the
// server is back. Does nothing when the last send succeeded.
func (r *statusReporter) RetryIfPending() {
	if r == nil {
		return
	}
	r.mu.Lock()
	failed := r.failed
	r.mu.Unlock()
	if failed {
		r.signal()
	}
}

// Run is the sender goroutine. It returns when ctx is cancelled and never
// sends after that, so a wrapper that is exiting reports nothing — a reload's
// old wrapper must not overwrite the state its replacement reports.
func (r *statusReporter) Run(ctx context.Context) {
	if r == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.wake:
		}
		if ctx.Err() != nil {
			return
		}
		r.sendLatest()
	}
}

// sendLatest sends once if a change is pending or the last send failed.
// dirty is cleared before notify runs, so a Report during the send marks it
// dirty again and earns a send of its own.
func (r *statusReporter) sendLatest() {
	r.mu.Lock()
	if !r.dirty && !r.failed {
		r.mu.Unlock()
		return
	}
	r.dirty = false
	state := r.latest
	r.mu.Unlock()

	err := r.notify()

	r.mu.Lock()
	defer r.mu.Unlock()
	if server.IsNotFound(err) {
		// The server has no status-changed route (it predates this feature)
		// or no such mission. A retry cannot succeed, so count it delivered.
		r.failed = false
		r.delivered = state
		if !r.loggedNotFound {
			r.loggedNotFound = true
			r.logger.Info("Server does not accept status-change notifications; not retrying", "error", err)
		}
		return
	}
	if err != nil {
		r.failed = true
		r.logger.Warn("Failed to notify server of Claude status change", "state", state, "error", err)
		return
	}
	r.failed = false
	r.delivered = state
}

func (r *statusReporter) signal() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}
