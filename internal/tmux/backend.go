package tmux

import (
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strings"

	"github.com/mieubrisse/stacktrace"

	"github.com/odyssey/agenc/internal/terminal"
)

// Backend is the tmux implementation of terminal.Backend. Pane IDs cross its
// boundary in stored form ("42"); it adds and strips tmux's "%" prefix.
type Backend struct {
	poolSessionName string
	logger          interface{ Printf(string, ...any) }

	// run executes tmux and returns stdout only; runCombined returns stdout and
	// stderr interleaved. Each call site uses whichever the original server code
	// used, because parsers must not see stderr while error messages want it.
	// Tests replace both.
	run         func(args ...string) ([]byte, error)
	runCombined func(args ...string) ([]byte, error)
}

var _ terminal.Backend = (*Backend)(nil)

// NewBackend returns a tmux backend whose pool session is poolSessionName.
func NewBackend(poolSessionName string, logger interface{ Printf(string, ...any) }) *Backend {
	return &Backend{
		poolSessionName: poolSessionName,
		logger:          logger,
		run: func(args ...string) ([]byte, error) {
			return exec.Command("tmux", args...).Output()
		},
		runCombined: func(args ...string) ([]byte, error) {
			return exec.Command("tmux", args...).CombinedOutput()
		},
	}
}

func (b *Backend) Name() string { return "tmux" }

// RequireRunning delegates to RequireRunningServer: AgenC never creates the
// tmux server (see server_ownership.go).
func (b *Backend) RequireRunning() error { return RequireRunningServer() }

// sessionExists checks whether a named tmux session exists.
// Uses tmux exact-match syntax (=name) to prevent prefix matching
// (e.g., "agenc" would otherwise match "agenc-pool").
func (b *Backend) sessionExists(sessionName string) bool {
	_, err := b.run("has-session", "-t", "="+sessionName)
	return err == nil
}

// EnsurePool creates the pool tmux session if it doesn't already exist.
// The session is created detached with a single placeholder window that is
// destroyed once real mission windows are added.
//
// This is the path that made AgenC the privacy identity of the user's own
// shells for six weeks: with no tmux server running, creating the pool session
// created the server too, and macOS then attributed every pane in it — the
// user's sessions included — to the agenc binary. It now refuses instead.
// See server_ownership.go.
func (b *Backend) EnsurePool() error {
	if b.sessionExists(b.poolSessionName) {
		return nil
	}

	cmd, err := NewSessionCommand("-d", "-s", b.poolSessionName, "-x", "200", "-y", "50")
	if err != nil {
		return stacktrace.Propagate(err, "cannot create the tmux pool session '%v'", b.poolSessionName)
	}
	output, err := cmd.CombinedOutput()
	if err != nil {
		return stacktrace.NewError("failed to create pool session: %v (output: %s)", err, string(output))
	}

	b.logger.Printf("Created tmux pool session: %s", b.poolSessionName)
	return nil
}

// EnsureSession creates a detached user session if it doesn't exist. Used by
// stash pop, which must call it serially because tmux new-session is not safe
// to call concurrently for the same session name. The same server-ownership
// refusal as EnsurePool applies.
func (b *Backend) EnsureSession(name string) error {
	if b.sessionExists(name) {
		return nil
	}
	createCmd, err := NewSessionCommand("-d", "-s", name)
	if err != nil {
		return stacktrace.Propagate(err, "cannot create tmux session %s", name)
	}
	if output, err := createCmd.CombinedOutput(); err != nil {
		return stacktrace.NewError("failed to create tmux session %s: %v (output: %s)", name, err, string(output))
	}
	b.logger.Printf("Created tmux session %s", name)
	return nil
}

// CreatePoolWindow creates a new window in the pool session running command,
// named windowName, and returns its pane ID in stored form.
func (b *Backend) CreatePoolWindow(windowName, command string) (string, error) {
	if err := b.EnsurePool(); err != nil {
		return "", err
	}

	target := fmt.Sprintf("=%s:", b.poolSessionName)
	windowTarget := fmt.Sprintf("%s:%s", b.poolSessionName, windowName)

	// Pin allow-rename=off on the new window so shell-emitted OSC title escapes
	// (e.g. zsh prompt themes writing `\e]2;<cwd>\a`) cannot overwrite the
	// mission title AgenC sets via rename-window. Without this, opening a side
	// shell inside the mission's window clobbers the title for users with
	// `allow-rename on` in their tmux config. See GitHub issue #5.
	output, err := b.runCombined(
		"new-window", "-d", "-P", "-F", "#{pane_id}", "-t", target, "-n", windowName, command,
		";",
		"set-window-option", "-t", windowTarget, "allow-rename", "off",
	)
	if err != nil {
		return "", stacktrace.NewError("failed to create pool window: %v (output: %s)", err, string(output))
	}

	// Parse pane ID from output (e.g. "%42") and strip the "%" prefix
	// to match the DB convention (database stores "42", not "%42").
	paneID := strings.TrimPrefix(strings.TrimSpace(string(output)), "%")
	b.logger.Printf("Created pool window %s (pane %s)", windowTarget, paneID)
	return paneID, nil
}

// DestroyWindow kills the tmux window containing the given pane. Uses the
// pane ID (immutable) rather than the window name (which may have been changed
// by title reconciliation). No-op if paneID is empty; a failure is logged, not
// returned, because the window may already be gone.
func (b *Backend) DestroyWindow(paneID string) error {
	if paneID == "" {
		return nil
	}
	output, err := b.runCombined("kill-window", "-t", "%"+paneID)
	if err != nil {
		// Non-fatal: window may already be gone
		b.logger.Printf("Warning: failed to destroy pool window for pane %s: %v (output: %s)", paneID, err, strings.TrimSpace(string(output)))
	}
	return nil
}

// KillOtherPanesInWindow kills any panes in the same tmux window as keepPaneID
// that are NOT keepPaneID. This cleans up side shell panes (created by the user
// via tmux split-window) so they don't linger in the pool after detach.
// Best-effort: logs warnings but does not return errors.
func (b *Backend) KillOtherPanesInWindow(keepPaneID string) {
	if keepPaneID == "" {
		return
	}
	keepTarget := "%" + keepPaneID

	// List all panes in the window containing keepPaneID, within the pool session.
	// We query all panes in the pool and filter by window_id to find siblings.
	output, err := b.run("list-panes", "-s", "-t", "="+b.poolSessionName, "-F", "#{pane_id} #{window_id}")
	if err != nil {
		return
	}

	// Find the window_id that contains keepPaneID
	var targetWindowID string
	for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), " ", 2)
		if len(parts) == 2 && parts[0] == keepTarget {
			targetWindowID = parts[1]
			break
		}
	}
	if targetWindowID == "" {
		return
	}

	// Kill every other pane in that window
	for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), " ", 2)
		if len(parts) != 2 {
			continue
		}
		paneID := parts[0]
		windowID := parts[1]
		if windowID == targetWindowID && paneID != keepTarget {
			if killOutput, err := b.runCombined("kill-pane", "-t", paneID); err != nil {
				b.logger.Printf("Warning: failed to kill extra pane %s in pool window: %v (output: %s)", paneID, err, strings.TrimSpace(string(killOutput)))
			} else {
				b.logger.Printf("Killed extra pane %s from pool window (side shell cleanup)", paneID)
			}
		}
	}
}

// PaneInSession checks whether a pane (by ID without "%" prefix) is currently
// visible in the given tmux session. Returns false if the session doesn't
// exist or the tmux command fails.
func (b *Backend) PaneInSession(paneID, session string) bool {
	target := "%" + paneID
	output, err := b.run("list-panes", "-s", "-t", "="+session, "-F", "#{pane_id}")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		if strings.TrimSpace(line) == target {
			return true
		}
	}
	return false
}

// PaneExists reports whether the pane is alive. Under tmux a linked window stays
// in the pool session, so asking the pool is correct. Returns false on any
// failure.
func (b *Backend) PaneExists(paneID string) bool {
	return b.PaneInSession(paneID, b.poolSessionName)
}

// ListMissionPanes queries tmux for all panes in the pool session (every pane
// created by CreatePoolWindow that is still alive, wherever it is shown) and
// returns their pane IDs (without "%" prefix) and process PIDs. Panes whose PID
// does not parse are dropped. tmux returns PIDs in the same call, so withPIDs
// is ignored.
func (b *Backend) ListMissionPanes(withPIDs bool) ([]terminal.PaneInfo, error) {
	output, err := b.run("list-panes", "-s", "-t", "="+b.poolSessionName, "-F", "#{pane_id} #{pane_pid}")
	if err != nil {
		return nil, fmt.Errorf("tmux list-panes failed: %w", err)
	}
	return parsePanePIDs(string(output)), nil
}

// SessionOfPane returns the name of the session tmux reports for the pane.
func (b *Backend) SessionOfPane(paneID string) (string, error) {
	output, err := b.run("display-message", "-p", "-t", "%"+paneID, "#{session_name}")
	if err != nil {
		return "", fmt.Errorf("tmux display-message failed: %w", err)
	}
	return strings.TrimSpace(string(output)), nil
}

// parsePanePIDs parses `list-panes -F "#{pane_id} #{pane_pid}"` output.
func parsePanePIDs(output string) []terminal.PaneInfo {
	var result []terminal.PaneInfo
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, " ", 2)
		if len(parts) != 2 {
			continue
		}
		paneID := strings.TrimPrefix(parts[0], "%")
		pid := 0
		_, _ = fmt.Sscanf(parts[1], "%d", &pid) // parse failure leaves pid=0, filtered by subsequent check
		if pid > 0 {
			result = append(result, terminal.PaneInfo{PaneID: paneID, PID: pid})
		}
	}
	return result
}

// LinkedSessions returns a map of pane IDs (without "%" prefix) to the sorted
// tmux session names they are linked into, excluding the pool session.
//
// A server with no sessions links nothing: an empty map and no error. If the
// tmux command fails otherwise, returns an empty map and the error, which wraps
// terminal.ErrNoServer when no tmux server is running.
func (b *Backend) LinkedSessions() (map[string][]string, error) {
	output, err := b.run("list-panes", "-a", "-F", "#{session_name} #{pane_id}")
	if err != nil {
		if tmuxStderr(err) == noSessionsMessage {
			return map[string][]string{}, nil
		}
		return map[string][]string{}, listPanesError(err)
	}
	return parsePaneSessions(string(output), b.poolSessionName), nil
}

// noSessionsMessage is what tmux list-panes fails with, whatever its target,
// when the server is running but has no sessions.
const noSessionsMessage = "no current target"

// SessionPaneIDs returns the set of pane IDs (without "%" prefix) in the given
// session. The set is empty, with no error, when tmux says there is no such
// session, including when no tmux server is running. Any other failure is an
// error: what the session shows is then unknown.
func SessionPaneIDs(session string) (map[string]bool, error) {
	panes := make(map[string]bool)
	// The colon makes tmux read the target as a session. list-panes takes a
	// window target, so without it a missing session falls back to another one.
	output, err := exec.Command("tmux", "list-panes", "-s", "-t", "="+session+":", "-F", "#{pane_id}").Output()
	if err != nil {
		stderr := tmuxStderr(err)
		if stderr == noSessionsMessage || strings.HasPrefix(stderr, "can't find session: ") {
			return panes, nil
		}
		err = listPanesError(err)
		if errors.Is(err, terminal.ErrNoServer) {
			return panes, nil
		}
		return nil, err
	}
	for _, paneID := range strings.Fields(string(output)) {
		panes[strings.TrimPrefix(paneID, "%")] = true
	}
	return panes, nil
}

// tmuxStderr returns what a failed tmux command wrote to stderr, trimmed, or ""
// when err carries none.
func tmuxStderr(err error) string {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return strings.TrimSpace(string(exitErr.Stderr))
	}
	return ""
}

// listPanesError adds tmux's stderr to a failed list-panes, and wraps
// terminal.ErrNoServer when that stderr says no server is running: tmux reports
// a socket nobody listens on as "no server running on <path>", and a missing
// socket as "error connecting to <path> (No such file or directory)". Any other
// connection error, such as a permission one, can come from a live server.
func listPanesError(err error) error {
	stderr := tmuxStderr(err)
	noServer := strings.HasPrefix(stderr, "no server running on ") ||
		(strings.HasPrefix(stderr, "error connecting to ") && strings.HasSuffix(stderr, "(No such file or directory)"))
	switch {
	case noServer:
		return fmt.Errorf("%w: %s", terminal.ErrNoServer, stderr)
	case stderr != "":
		return fmt.Errorf("tmux list-panes failed: %w: %s", err, stderr)
	default:
		return fmt.Errorf("tmux list-panes failed: %w", err)
	}
}

// parsePaneSessions parses `list-panes -a -F "#{session_name} #{pane_id}"`
// output into pane ID -> sorted non-pool session names.
func parsePaneSessions(output, poolSessionName string) map[string][]string {
	// Collect which sessions each pane appears in (excluding pool)
	paneSessions := make(map[string]map[string]bool)
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		parts := strings.SplitN(line, " ", 2)
		if len(parts) != 2 {
			continue
		}
		sessionName := parts[0]
		if sessionName == poolSessionName {
			continue
		}
		paneID := strings.TrimPrefix(parts[1], "%")
		if paneSessions[paneID] == nil {
			paneSessions[paneID] = make(map[string]bool)
		}
		paneSessions[paneID][sessionName] = true
	}

	// Convert to sorted slices for deterministic output
	result := make(map[string][]string, len(paneSessions))
	for paneID, sessions := range paneSessions {
		names := make([]string, 0, len(sessions))
		for name := range sessions {
			names = append(names, name)
		}
		sort.Strings(names)
		result[paneID] = names
	}
	return result
}

// findWindowIndex returns the window index of paneID in `list-panes -F
// "#{pane_id} #{window_index}"` output, or "" when the pane is absent.
func findWindowIndex(output, paneID string) string {
	paneTarget := "%" + paneID
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), " ", 2)
		if len(parts) == 2 && parts[0] == paneTarget {
			return parts[1]
		}
	}
	return ""
}

// ShowWindow links the pool window containing the given pane into the target
// session. Uses the pane ID (immutable) rather than the window name (which may
// have been changed by title reconciliation). When focus is set it then
// switches focus to that window, best-effort.
func (b *Backend) ShowWindow(paneID, session string, focus bool) error {
	output, err := b.runCombined("link-window", "-d", "-a", "-s", "%"+paneID, "-t", "="+session+":")
	if err != nil {
		return stacktrace.NewError("failed to link window by pane: %v (output: %s)", err, string(output))
	}
	if focus {
		b.FocusWindow(paneID, session)
	}
	return nil
}

// FocusWindow switches focus to the window containing the given pane in the
// specified tmux session. Best-effort: errors are silently ignored.
// Uses the pane ID to find the window index in the target session, which is
// reliable even after title reconciliation renames the window.
func (b *Backend) FocusWindow(paneID, session string) {
	output, err := b.run("list-panes", "-s", "-t", "="+session, "-F", "#{pane_id} #{window_index}")
	if err != nil {
		return
	}
	if idx := findWindowIndex(string(output), paneID); idx != "" {
		//nolint:errcheck // best-effort
		b.runCombined("select-window", "-t", fmt.Sprintf("%s:%s", session, idx))
	}
}

// HideWindow unlinks the window containing the given pane from the session.
// Uses the pane ID (immutable) rather than the window name (which may have been
// changed by title reconciliation). The window continues to exist in the pool.
func (b *Backend) HideWindow(paneID, session string) error {
	// Find the window index in the target session that contains this pane
	output, err := b.run("list-panes", "-s", "-t", "="+session, "-F", "#{pane_id} #{window_index}")
	if err != nil {
		return stacktrace.NewError("failed to list panes in session %s: %v", session, err)
	}
	windowIndex := findWindowIndex(string(output), paneID)
	if windowIndex == "" {
		return stacktrace.NewError("pane %s not found in session %s", paneID, session)
	}

	unlinkOutput, err := b.runCombined("unlink-window", "-t", fmt.Sprintf("%s:%s", session, windowIndex))
	if err != nil {
		return stacktrace.NewError("failed to unlink window: %v (output: %s)", err, string(unlinkOutput))
	}
	return nil
}

// TitleCarriesStatus is false: tmux shows mission status in its status bar,
// not in window names.
func (b *Backend) TitleCarriesStatus() bool { return false }

// SetTitle renames the window containing paneID, but only when the pane is the
// sole pane in its window (a side shell the user split off shares the window,
// and renaming would clobber what they see). applied=false with a nil error
// means the guard declined, including when detection itself failed.
func (b *Backend) SetTitle(paneID, title string) (bool, error) {
	paneTarget := "%" + paneID
	out, err := b.run("display-message", "-p", "-t", paneTarget, "#{window_panes}")
	if err != nil || strings.TrimSpace(string(out)) != "1" {
		return false, nil
	}
	if output, err := b.runCombined("rename-window", "-t", paneTarget, title); err != nil {
		return false, stacktrace.NewError("tmux rename-window failed for pane %s: %v (output: %s)", paneID, err, strings.TrimSpace(string(output)))
	}
	return true, nil
}

// SendKeys sends keystrokes to the given pane by invoking tmux send-keys. Keys
// are passed as separate arguments — no shell interpolation. Uses tmux's native
// key name syntax (Enter, C-c, Escape, etc.).
func (b *Backend) SendKeys(paneID string, keys []string) error {
	args := append([]string{"send-keys", "-t", "%" + paneID}, keys...)
	output, err := b.runCombined(args...)
	if err != nil {
		return stacktrace.NewError("tmux send-keys failed: %v (output: %s)", err, strings.TrimSpace(string(output)))
	}
	return nil
}

// RespawnPane restarts the pane's process with command, in place. remain-on-exit
// is held on for the window while beforeRespawn runs (it stops the old wrapper)
// so the window survives its process exiting, and is restored to off even when
// beforeRespawn fails, in which case the pane is not respawned. The pane ID is
// unchanged by tmux respawn-pane, so the same ID is returned.
func (b *Backend) RespawnPane(paneID, command string, beforeRespawn func() error) (string, error) {
	targetPane := "%" + paneID

	// Verify pane still exists
	output, err := b.run("display-message", "-p", "-t", targetPane, "#{pane_id}")
	if err != nil || strings.TrimSpace(string(output)) != targetPane {
		return "", fmt.Errorf("tmux pane %s no longer exists", paneID)
	}

	// Resolve window ID from pane ID
	output, err = b.runCombined("display-message", "-p", "-t", targetPane, "#{window_id}")
	if err != nil {
		return "", fmt.Errorf("failed to resolve window ID: %v", err)
	}
	windowID := strings.TrimSpace(string(output))

	// Set remain-on-exit on
	if output, err := b.runCombined("set-option", "-w", "-t", windowID, "remain-on-exit", "on"); err != nil {
		return "", fmt.Errorf("failed to set remain-on-exit: %v (output: %s)", err, string(output))
	}

	// Ensure cleanup
	defer func() {
		_, _ = b.runCombined("set-option", "-w", "-t", windowID, "remain-on-exit", "off") // best-effort cleanup; nothing to do if it fails
	}()

	if beforeRespawn != nil {
		if err := beforeRespawn(); err != nil {
			return "", err
		}
	}

	if output, err := b.runCombined("respawn-pane", "-k", "-t", targetPane, command); err != nil {
		return "", fmt.Errorf("tmux respawn-pane failed: %v (output: %s)", err, string(output))
	}
	return paneID, nil
}
