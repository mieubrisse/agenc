package wrapper

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/odyssey/agenc/internal/server"
)

// countingNotify is the notify stub the reporter tests hand to
// newStatusReporter. It counts calls, can be made to block on a gate, and can
// be made to fail on chosen calls.
type countingNotify struct {
	calls atomic.Int32

	// gate, when non-nil, is waited on by every call before it returns.
	gate chan struct{}
	// gateOn, when non-nil, is waited on only by the listed 1-based calls.
	gateOn map[int32]chan struct{}
	// started receives once per call, non-blocking, as the call begins.
	started chan struct{}
	// failOn holds the 1-based call numbers that return an error.
	failOn map[int32]bool
	// onCall, when non-nil, runs at the start of each call.
	onCall func(callNumber int32)
}

func (n *countingNotify) notify() error {
	callNumber := n.calls.Add(1)
	if n.onCall != nil {
		n.onCall(callNumber)
	}
	if n.started != nil {
		select {
		case n.started <- struct{}{}:
		default:
		}
	}
	if n.gate != nil {
		<-n.gate
	}
	if gate, ok := n.gateOn[callNumber]; ok {
		<-gate
	}
	if n.failOn[callNumber] {
		return errors.New("injected notify failure")
	}
	return nil
}

// startTestReporter runs a reporter's sender goroutine and registers a cleanup
// that cancels it and waits for Run to return, so every test proves the sender
// exits on cancel rather than leaking.
func startTestReporter(t *testing.T, notify func() error) *statusReporter {
	t.Helper()
	reporter := newStatusReporter(notify, slog.Default())
	ctx, cancel := context.WithCancel(context.Background())
	runReturned := make(chan struct{})
	go func() {
		reporter.Run(ctx)
		close(runReturned)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-runReturned:
		case <-time.After(2 * time.Second):
			t.Error("statusReporter.Run did not return after its context was cancelled")
		}
	})
	return reporter
}

// waitForCalls polls until notify has been called at least want times.
func waitForCalls(t *testing.T, n *countingNotify, want int32) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for n.calls.Load() < want {
		if time.Now().After(deadline) {
			t.Fatalf("notify called %d times, want at least %d", n.calls.Load(), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// settle gives the sender goroutine time to make a call it should NOT make.
// Only used before negative assertions ("no further call"), which no polled
// condition can prove; positive outcomes are polled with waitForDelivered.
func settle() { time.Sleep(200 * time.Millisecond) }

// lastDelivered is the state the server last acknowledged.
func (r *statusReporter) lastDelivered() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.delivered
}

// waitForDelivered polls until the reporter has delivered want and the stub
// has been called at least minCalls times, failing after a deadline.
func waitForDelivered(t *testing.T, r *statusReporter, n *countingNotify, want string, minCalls int32) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for r.lastDelivered() != want || n.calls.Load() < minCalls {
		if time.Now().After(deadline) {
			t.Fatalf("delivered = %q after %d notify calls, want %q after at least %d", r.lastDelivered(), n.calls.Load(), want, minCalls)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A PostToolUse storm reports "busy" once per tool call. Only the first is a
// transition, so only the first may reach the server.
func TestStatusReporterDedupesRepeatedState(t *testing.T) {
	stub := &countingNotify{}
	reporter := startTestReporter(t, stub.notify)

	for range 20 {
		reporter.Report("busy")
	}
	waitForDelivered(t, reporter, stub, "busy", 1)
	settle()

	if got := stub.calls.Load(); got != 1 {
		t.Errorf("notify called %d times for 20 identical reports, want 1", got)
	}
}

// While one send is in flight, later states coalesce to the latest: the server
// reads live state, so intermediate states are worth nothing once superseded.
func TestStatusReporterCoalescesToLatest(t *testing.T) {
	var idleReported atomic.Bool
	var lastCallSawIdle atomic.Bool
	stub := &countingNotify{
		gate:    make(chan struct{}),
		started: make(chan struct{}, 1),
		onCall: func(int32) {
			lastCallSawIdle.Store(idleReported.Load())
		},
	}
	reporter := startTestReporter(t, stub.notify)

	reporter.Report("busy")
	select {
	case <-stub.started:
	case <-time.After(2 * time.Second):
		t.Fatal("first notify never started")
	}

	reporter.Report("needs_attention")
	reporter.Report("idle")
	idleReported.Store(true)

	close(stub.gate)
	waitForDelivered(t, reporter, stub, "idle", 2)
	settle()

	if got := stub.calls.Load(); got > 2 {
		t.Errorf("notify called %d times, want at most 2 (the in-flight send plus one coalesced send)", got)
	}
	if !lastCallSawIdle.Load() {
		t.Error("the last notify started before the idle report, so the server may never see idle")
	}
}

// A failed send leaves the transition pending; the next heartbeat re-sends it.
// Once delivered, a heartbeat with nothing pending sends nothing.
func TestStatusReporterRetriesAfterFailure(t *testing.T) {
	stub := &countingNotify{failOn: map[int32]bool{1: true}}
	reporter := startTestReporter(t, stub.notify)

	reporter.Report("busy")
	waitForCalls(t, stub, 1)
	settle()
	if got := stub.calls.Load(); got != 1 {
		t.Fatalf("notify called %d times before any retry, want 1", got)
	}

	reporter.RetryIfPending()
	waitForDelivered(t, reporter, stub, "busy", 2)

	reporter.RetryIfPending()
	settle()
	if got := stub.calls.Load(); got != 2 {
		t.Errorf("notify called %d times after a retry with nothing pending, want 2", got)
	}
}

// A transition back to the last delivered state while a send is in flight must
// still be sent. Comparing against "delivered" in Report would see the return
// to X as no change — delivered is still X until the in-flight send of Y
// lands — and the server would be left showing Y.
func TestStatusReporterSendsReturnToDeliveredStateDuringInFlightSend(t *testing.T) {
	gate := make(chan struct{})
	stub := &countingNotify{
		started: make(chan struct{}, 1),
		gateOn:  map[int32]chan struct{}{2: gate},
	}
	reporter := startTestReporter(t, stub.notify)

	reporter.Report("idle")
	waitForDelivered(t, reporter, stub, "idle", 1)
	<-stub.started // drain call 1's start signal

	reporter.Report("busy")
	select {
	case <-stub.started:
	case <-time.After(2 * time.Second):
		t.Fatal("the send of busy never started")
	}
	reporter.Report("idle")
	close(gate)

	waitForDelivered(t, reporter, stub, "idle", 3)
}

// Report is called with stateMu held, and the server's reconcile reads the
// wrapper's /status under the same lock, so Report must never wait on notify.
func TestStatusReporterReportDoesNotBlock(t *testing.T) {
	stub := &countingNotify{gate: make(chan struct{})}
	reporter := startTestReporter(t, stub.notify)
	// Registered after startTestReporter so it runs first (cleanups are LIFO):
	// the in-flight notify must be released before Run can be waited on.
	t.Cleanup(func() { close(stub.gate) })

	states := []string{"busy", "needs_attention", "idle", "quota_blocked"}
	start := time.Now()
	for i := range 1000 {
		reporter.Report(states[i%len(states)])
	}
	// The bound is loose so it holds under -race on a loaded CI runner; a
	// Report that blocked on notify would never return at all.
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("1000 Report calls took %v with notify blocked, want under 1s", elapsed)
	}
}

// A nil reporter (headless missions, tests that never start one) must be a
// no-op rather than a panic, because handleClaudeUpdate calls it
// unconditionally.
func TestStatusReporterNilIsNoOp(t *testing.T) {
	var reporter *statusReporter
	reporter.Report("busy")
	reporter.RetryIfPending()
}

// lastReported is the most recent state handed to Report.
func (r *statusReporter) lastReported() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.latest
}

// Every arm of handleClaudeUpdate, quota arms included, must leave the
// reporter holding the state the server's reconcile will read.
func TestHandleClaudeUpdateReportsEveryTransition(t *testing.T) {
	t.Setenv("TMUX", "")
	setup := setupTest(t)
	t.Cleanup(setup.cleanup)

	w := createTestWrapper(setup.agencDirpath, setup.missionID, "github.com/test/repo")
	w.statusReporter = newStatusReporter(func() error { return nil }, slog.Default())

	steps := []struct {
		name  string
		cmd   Command
		state string
	}{
		{"UserPromptSubmit", Command{Event: "UserPromptSubmit"}, "busy"},
		{"permission prompt", Command{Event: "Notification", NotificationType: "permission_prompt", PayloadParsed: true}, "needs_attention"},
		{"PostToolUse", Command{Event: "PostToolUse"}, "busy"},
		{"Stop", Command{Event: "Stop"}, "idle"},
		{"next prompt", Command{Event: "UserPromptSubmit"}, "busy"},
		{"quota StopFailure", Command{Event: "StopFailure", HookError: claudeQuotaErrorKind, PayloadParsed: true}, "quota_blocked"},
		{"quota resumed", Command{Event: "Notification", NotificationType: claudeQuotaResumedNotificationType, PayloadParsed: true}, "busy"},
		{"non-quota StopFailure", Command{Event: "StopFailure", HookError: "server_error", PayloadParsed: true}, "idle"},
	}

	for _, step := range steps {
		w.handleClaudeUpdate(step.cmd)
		live := w.getClaudeStateStringUnderLock()
		if live != step.state {
			t.Fatalf("%s: precondition: wrapper state = %q, want %q", step.name, live, step.state)
		}
		if got := w.statusReporter.lastReported(); got != live {
			t.Errorf("%s: reporter last state = %q, want %q (getClaudeStateString)", step.name, got, live)
		}
	}
}

// TestWrapperTmuxColourCallsUnchanged pins the tmux tab-colour calls each arm
// of handleClaudeUpdate makes, as they stood at 6a9a86a, so wiring the status
// reporter into that function cannot disturb them. No earlier test pinned
// them. A fake `tmux` on PATH records every argv; display-message answers with
// a window ID so the set-option calls go ahead.
func TestWrapperTmuxColourCallsUnchanged(t *testing.T) {
	setup := setupTest(t)
	t.Cleanup(setup.cleanup)

	fakeBinDirpath := t.TempDir()
	tmuxLogFilepath := filepath.Join(fakeBinDirpath, "tmux.log")
	fakeTmux := fmt.Sprintf(`#!/bin/sh
echo "$*" >> %q
if [ "$1" = "display-message" ]; then echo "@7"; fi
`, tmuxLogFilepath)
	if err := os.WriteFile(filepath.Join(fakeBinDirpath, "tmux"), []byte(fakeTmux), 0755); err != nil {
		t.Fatalf("failed to write fake tmux: %v", err)
	}
	t.Setenv("PATH", fakeBinDirpath+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TMUX", "/tmp/fake-tmux,1,0")
	t.Setenv("TMUX_PANE", "%1")

	w := createTestWrapper(setup.agencDirpath, setup.missionID, "github.com/test/repo")
	w.windowBusyBackgroundColor = "busybg"
	w.windowBusyForegroundColor = "busyfg"
	w.windowAttentionBackgroundColor = "attnbg"
	w.windowAttentionForegroundColor = ""

	const (
		busy  = "set-option -w -t @7 window-status-style bg=busybg,fg=busyfg"
		attn  = "set-option -w -t @7 window-status-style bg=attnbg"
		reset = "set-option -wu -t @7 window-status-style"
	)

	steps := []struct {
		name string
		cmd  Command
		want []string
	}{
		{"UserPromptSubmit paints busy", Command{Event: "UserPromptSubmit"}, []string{busy}},
		{"permission prompt paints attention", Command{Event: "Notification", NotificationType: "permission_prompt", PayloadParsed: true}, []string{attn}},
		{"PostToolUse paints busy", Command{Event: "PostToolUse"}, []string{busy}},
		{"elicitation dialog paints attention", Command{Event: "Notification", NotificationType: "elicitation_dialog", PayloadParsed: true}, []string{attn}},
		{"PostToolUseFailure paints busy", Command{Event: "PostToolUseFailure"}, []string{busy}},
		{"Stop resets", Command{Event: "Stop"}, []string{reset}},
		{"next prompt paints busy", Command{Event: "UserPromptSubmit"}, []string{busy}},
		{"subagent StopFailure paints nothing", Command{Event: "StopFailure", AgentID: "a1", PayloadParsed: true}, nil},
		{"quota StopFailure paints nothing", Command{Event: "StopFailure", HookError: claudeQuotaErrorKind, PayloadParsed: true}, nil},
		{"quota resumed paints busy", Command{Event: "Notification", NotificationType: claudeQuotaResumedNotificationType, PayloadParsed: true}, []string{busy}},
		{"quota resumed without a block paints nothing", Command{Event: "Notification", NotificationType: claudeQuotaResumedNotificationType, PayloadParsed: true}, nil},
		{"quota StopFailure again paints nothing", Command{Event: "StopFailure", HookError: claudeQuotaErrorKind, PayloadParsed: true}, nil},
		{"quota abandoned resets", Command{Event: "Notification", NotificationType: claudeQuotaAbandonedNotificationType, PayloadParsed: true}, []string{reset}},
		{"next prompt paints busy again", Command{Event: "UserPromptSubmit"}, []string{busy}},
		{"non-quota StopFailure resets", Command{Event: "StopFailure", HookError: "server_error", PayloadParsed: true}, []string{reset}},
	}

	for _, step := range steps {
		_ = os.Remove(tmuxLogFilepath)
		w.handleClaudeUpdate(step.cmd)

		var got []string
		if raw, err := os.ReadFile(tmuxLogFilepath); err == nil {
			for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
				if line == "" || strings.HasPrefix(line, "display-message") {
					continue
				}
				got = append(got, line)
			}
		}
		if strings.Join(got, "\n") != strings.Join(step.want, "\n") {
			t.Errorf("%s: tmux calls = %q, want %q", step.name, got, step.want)
		}
	}
}

// reportInitialStatus reports the starting state once the socket is ready.
func TestReportInitialStatusReportsOnceSocketIsReady(t *testing.T) {
	w := &Wrapper{socketReady: make(chan struct{}), claudeIdle: true}
	w.statusReporter = newStatusReporter(func() error { return nil }, slog.Default())

	returned := make(chan struct{})
	go func() {
		w.reportInitialStatus(context.Background())
		close(returned)
	}()

	select {
	case <-returned:
		t.Fatal("reportInitialStatus returned before the socket was ready")
	case <-time.After(50 * time.Millisecond):
	}
	if got := w.statusReporter.lastReported(); got != "" {
		t.Fatalf("reported %q before the socket was ready", got)
	}

	w.markSocketReady()
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatal("reportInitialStatus did not return after the socket became ready")
	}
	if got := w.statusReporter.lastReported(); got != "idle" {
		t.Errorf("initial report = %q, want \"idle\"", got)
	}
}

// A wrapper shutting down before its socket ever listened reports nothing.
func TestReportInitialStatusReturnsOnCancelWithoutReporting(t *testing.T) {
	w := &Wrapper{socketReady: make(chan struct{}), claudeIdle: true}
	w.statusReporter = newStatusReporter(func() error { return nil }, slog.Default())

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	returned := make(chan struct{})
	go func() {
		w.reportInitialStatus(ctx)
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatal("reportInitialStatus did not return after its context was cancelled")
	}
	if got := w.statusReporter.lastReported(); got != "" {
		t.Errorf("reported %q after cancel, want nothing", got)
	}
}

// The server answers a status-changed notify with 204 and then reconciles
// asynchronously, reading the wrapper's live state. A reconcile can therefore
// display a state the wrapper never delivered. If the wrapper goes A, then B
// while A's send is in flight, then back to A before that send returns, the
// title can end up showing B — so every real change must get a send whose
// reconcile starts after it, even when the latest state equals the last one
// delivered.
func TestStatusReporterResendsAfterABAWhenServerReadsLiveState(t *testing.T) {
	var liveMu sync.Mutex
	live := "needs_attention"
	setLive := func(state string) {
		liveMu.Lock()
		live = state
		liveMu.Unlock()
	}

	var titleMu sync.Mutex
	title := ""
	readTitle := func() string {
		titleMu.Lock()
		defer titleMu.Unlock()
		return title
	}

	var sends atomic.Int32
	firstInFlight := make(chan struct{})
	releaseFirst := make(chan struct{})
	firstReconcileGate := make(chan struct{})
	reconcileDone := make(chan struct{}, 10)

	notify := func() error {
		n := sends.Add(1)
		// The server's reconcile runs after it has answered, reading live state.
		go func() {
			if n == 1 {
				<-firstReconcileGate
			}
			liveMu.Lock()
			state := live
			liveMu.Unlock()
			titleMu.Lock()
			title = state
			titleMu.Unlock()
			reconcileDone <- struct{}{}
		}()
		if n == 1 {
			close(firstInFlight)
			<-releaseFirst
		}
		return nil
	}
	reporter := startTestReporter(t, notify)

	reporter.Report("needs_attention")
	<-firstInFlight

	// The user approves; the tool runs.
	setLive("busy")
	reporter.Report("busy")
	// The first send's reconcile reads busy.
	close(firstReconcileGate)
	<-reconcileDone
	// The next permission prompt arrives before the first send has returned.
	setLive("needs_attention")
	reporter.Report("needs_attention")
	close(releaseFirst)

	deadline := time.Now().Add(5 * time.Second)
	for readTitle() != "needs_attention" {
		if time.Now().After(deadline) {
			t.Fatalf("title = %q after %d sends while Claude is needs_attention", readTitle(), sends.Load())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A tmux wrapper must not report status: tmux titles do not carry it, and a
// server without the route would make the reporter retry on every heartbeat.
// Only a wrapper in a Rex block gets a reporter.
func TestNewStatusReporterForPaneOnlyUnderRex(t *testing.T) {
	notify := func() error { return nil }
	for _, paneID := range []string{"42", "", "%3"} {
		if reporter := newStatusReporterForPane(paneID, notify, slog.Default()); reporter != nil {
			t.Errorf("newStatusReporterForPane(%q) returned a reporter, want nil", paneID)
		}
	}
	if reporter := newStatusReporterForPane("block:0f3c", notify, slog.Default()); reporter == nil {
		t.Error("newStatusReporterForPane(\"block:0f3c\") returned nil, want a reporter")
	}
	// A nil reporter's Run must return at once rather than panic.
	var reporter *statusReporter
	reporter.Run(context.Background())
}

// A 404 means the server has no status-changed route or no such mission;
// retrying cannot help, so the transition counts as delivered.
func TestStatusReporterDoesNotRetryNotFound(t *testing.T) {
	var calls atomic.Int32
	notify := func() error {
		calls.Add(1)
		return &server.ResponseError{StatusCode: http.StatusNotFound}
	}
	reporter := startTestReporter(t, notify)

	reporter.Report("busy")
	deadline := time.Now().Add(5 * time.Second)
	for calls.Load() < 1 {
		if time.Now().After(deadline) {
			t.Fatal("notify never called")
		}
		time.Sleep(5 * time.Millisecond)
	}
	settle()
	reporter.RetryIfPending()
	reporter.RetryIfPending()
	settle()

	if got := calls.Load(); got != 1 {
		t.Errorf("notify called %d times after a 404 and two heartbeats, want 1", got)
	}
}
