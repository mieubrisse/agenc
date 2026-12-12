package server

import (
	"github.com/odyssey/agenc/internal/database"
)

// resolveUnlinkTargets returns the tmux sessions a mission's window should be
// unlinked from on detach, given every non-pool session the window is currently
// linked into.
//
// When the caller's own session holds the window, that session alone is the
// target: a window can be linked into several sessions at once, and detaching
// from the terminal you are sitting in must not yank the mission out of another
// session that is still using it.
//
// When the caller's session does NOT hold the window, the user is detaching a
// mission that lives in some other session (a common case when several tmux
// sessions are open at once). Unlinking everywhere it lives is the only outcome
// that satisfies detach's postcondition, because a mission counts as attached
// while its pane is linked into any non-pool session.
//
// An empty result means the window is already pool-only — there is nothing to
// unlink.
func resolveUnlinkTargets(callerSession string, linkedSessions []string) []string {
	for _, linkedSession := range linkedSessions {
		if linkedSession == callerSession {
			return []string{callerSession}
		}
	}
	return linkedSessions
}

// linkedPaneIDs returns the set of pane IDs (stored form, no "%") that are
// visible in at least one session besides the pool. It is derived from the
// backend's LinkedSessions; pane IDs are used rather than window names because
// window names can be renamed, while pane IDs are immutable for the lifetime of
// the pane.
//
// If the backend query fails (e.g., no tmux server running), returns an empty
// map so callers fall through to their unattached behaviour (the idle reaper
// treats every mission as unattached; the attach guard counts zero).
func (s *Server) linkedPaneIDs() map[string]bool {
	paneSessions, err := s.terminal.LinkedSessions()
	if err != nil {
		return map[string]bool{}
	}
	linked := make(map[string]bool, len(paneSessions))
	for paneID := range paneSessions {
		linked[paneID] = true
	}
	return linked
}

// linkedPaneSessions returns pane ID -> sorted non-pool sessions showing it,
// or an empty map when the backend query fails.
func (s *Server) linkedPaneSessions() map[string][]string {
	paneSessions, err := s.terminal.LinkedSessions()
	if err != nil || paneSessions == nil {
		return map[string][]string{}
	}
	return paneSessions
}

// computeMissionAttached reports whether a mission is currently attached: its
// tmux pane is present in the linked-pane set (panes linked into a session
// outside the pool). A mission with no pane is never attached.
func computeMissionAttached(paneID *string, linkedPanes map[string]bool) bool {
	return paneID != nil && linkedPanes[*paneID]
}

// countAttachedToNonPool returns the number of active missions currently
// attached to a non-pool tmux session. Used by the attached-mission-limit
// guard. Live-computed via a tmux query; DB errors and tmux failures fall
// back to zero rather than blocking the caller, matching linkedPaneIDs'
// existing degradation behavior.
func (s *Server) countAttachedToNonPool() int {
	missions, err := s.db.ListMissions(database.ListMissionsParams{})
	if err != nil {
		s.logger.Printf("Warning: countAttachedToNonPool failed to list missions: %v (treating count as 0)", err)
		return 0
	}
	linkedPanes := s.linkedPaneIDs()
	count := 0
	for _, m := range missions {
		if computeMissionAttached(m.TmuxPane, linkedPanes) {
			count++
		}
	}
	return count
}

// isMissionAttachedToNonPool reports whether the given mission is currently
// linked into any non-pool tmux session. Used by the attach handler to skip
// the guard for the re-attach no-op case (already-attached missions do not
// consume a new slot).
func (s *Server) isMissionAttachedToNonPool(m *database.Mission) bool {
	if m == nil {
		return false
	}
	linkedPanes := s.linkedPaneIDs()
	return computeMissionAttached(m.TmuxPane, linkedPanes)
}
