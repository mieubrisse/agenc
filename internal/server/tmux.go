package server

import (
	"errors"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/database"
)

const (
	// maxTmuxWindowTitleLen is the maximum character length for tmux window titles.
	maxTmuxWindowTitleLen = 30
)

// reconcileTmuxWindowTitle examines all available data for a mission and
// converges the tmux window to the correct title. This function is idempotent
// and can be called from any context (scanner, summarizer, mission switch).
//
// Title priority (highest to lowest):
//  1. Active session's custom_title (from /rename)
//  2. Active session's agenc_custom_title (user-set via CLI)
//  3. Active session's auto_summary (from Claude or AgenC summarizer)
//  4. Repo short name (from git_repo)
//  5. Mission short ID (fallback)
//
// The mission's title lock is held for the whole body, so the state read and
// the title write of one reconcile are never interleaved with another
// reconcile of the same mission.
func (s *Server) reconcileTmuxWindowTitle(missionID string) {
	unlock := s.lockMissionTitle(missionID)
	defer unlock()

	// Step 1: Get the active session's metadata
	activeSession, err := s.db.GetActiveSession(missionID)
	if err != nil {
		s.logger.Printf("Tmux reconcile: failed to get active session for %s: %v", missionID, err)
		return
	}

	// Step 2: Get mission data for tmux_pane and git_repo
	mission, err := s.db.GetMission(missionID)
	if err != nil || mission == nil {
		return
	}

	// Step 3: Determine the best title
	repoTitle := ""
	cfg, _, cfgErr := config.ReadAgencConfig(s.agencDirpath)
	if cfgErr == nil && cfg != nil && mission.GitRepo != "" {
		repoTitle = cfg.GetRepoTitle(mission.GitRepo)
	}

	bestTitle := determineBestTitle(activeSession, mission, repoTitle)

	// Under a backend whose titles carry status (Rex), read the live Claude
	// state from the wrapper. Under tmux the wrapper is never queried: tmux
	// shows status as tab colours, and its titles stay byte-identical. A
	// mission with no pane gets no title, so its wrapper is not asked either.
	status := ""
	hasPane := mission.TmuxPane != nil && *mission.TmuxPane != ""
	if hasPane && s.terminal.TitleCarriesStatus() {
		// A body carrying a status emoji would show a second, false status.
		bestTitle = stripStatusEmoji(bestTitle)
		wrapperStatus, err := s.queryWrapperStatus(missionID, wrapperQueryTimeout)
		switch {
		case errors.Is(err, errWrapperNotRunning):
			// No wrapper, so no status: the title carries none.
		case err != nil:
			// The wrapper is running but its state could not be read. Renaming
			// now would wipe the emoji the tab already shows, so keep it; the
			// next notify or reconcile will read the state again.
			s.logger.Printf("Tmux reconcile [%s]: keeping title, status read failed: %v", mission.ShortID, err)
			return
		default:
			status = statusEmoji(wrapperStatus.ClaudeState)
		}
	}

	s.logger.Printf("Tmux reconcile [%s]: bestTitle=%q (custom=%q, agencCustom=%q, auto=%q)",
		mission.ShortID, bestTitle,
		sessionField(activeSession, func(s *database.Session) string { return s.CustomTitle }),
		sessionField(activeSession, func(s *database.Session) string { return s.AgencCustomTitle }),
		sessionField(activeSession, func(s *database.Session) string { return s.AutoSummary }),
	)

	// Step 4: Apply the title to the terminal
	s.applyTmuxTitle(mission, bestTitle, status)
}

// statusEmoji maps a wrapper Claude state (getClaudeStateString) to the
// status emoji a Rex tab title starts with. Unknown and empty states, which
// include "no wrapper", map to "" so the title carries no status.
func statusEmoji(claudeState string) string {
	switch claudeState {
	case "needs_attention":
		return "🔴"
	case "busy", "quota_blocked":
		return "🟡"
	case "idle":
		return "🟢"
	default:
		return ""
	}
}

// statusEmojiStripper removes every status emoji statusEmoji can return.
var statusEmojiStripper = strings.NewReplacer("🔴", "", "🟡", "", "🟢", "")

// stripStatusEmoji removes the status emoji from a title body, so a title such
// as a /rename cannot spoof the status a Rex tab shows. composeWindowTitle
// collapses any whitespace left behind.
func stripStatusEmoji(title string) string {
	return statusEmojiStripper.Replace(title)
}

// composeWindowTitle builds a window title: the repo emoji and title,
// truncated to maxTmuxWindowTitleLen, with the status emoji prepended after
// truncation so a long title can never push the status off the tab. With an
// empty statusEmoji the result is byte-identical to the pre-status tmux title.
func composeWindowTitle(repoEmoji, title, statusEmoji string) string {
	return prependEmoji(statusEmoji, truncateTitle(prependEmoji(repoEmoji, title), maxTmuxWindowTitleLen))
}

// lockMissionTitle takes the per-mission title lock and returns its unlock
// function. It covers one mission's compose-and-apply only; never hold it
// across another mission's work.
func (s *Server) lockMissionTitle(missionID string) (unlock func()) {
	value, _ := s.titleLocks.LoadOrStore(missionID, &sync.Mutex{})
	mu := value.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// determineBestTitle picks the best available title using the priority chain.
func determineBestTitle(activeSession *database.Session, mission *database.Mission, repoTitle string) string {
	// Priority 1: custom_title from /rename
	if activeSession != nil && activeSession.CustomTitle != "" {
		return activeSession.CustomTitle
	}

	// Priority 2: agenc_custom_title from user rename
	if activeSession != nil && activeSession.AgencCustomTitle != "" {
		return activeSession.AgencCustomTitle
	}

	// Priority 3: auto_summary
	if activeSession != nil && activeSession.AutoSummary != "" {
		return activeSession.AutoSummary
	}

	// Priority 4: repo title (from config), falling back to repo short name
	if repoTitle != "" {
		return repoTitle
	}
	if mission.GitRepo != "" {
		repoName := extractRepoShortName(mission.GitRepo)
		if repoName != "" {
			return repoName
		}
	}

	// Priority 5: mission short ID
	return mission.ShortID
}

// resolveEmojiForMission returns the emoji to prepend to the tmux window title
// for a mission. Returns empty string if no emoji applies.
//
// Priority:
//  1. Adjutant missions → 🤖
//  2. Repo with configured emoji → that emoji
//  3. Blank missions (no repo, not adjutant) → 🦀
//  4. Repo without configured emoji → "" (no prefix)
func resolveEmojiForMission(agencDirpath string, mission *database.Mission, cfg *config.AgencConfig) string {
	if config.IsMissionAdjutant(agencDirpath, mission.ID) {
		return "🤖"
	}
	if mission.GitRepo != "" {
		return cfg.GetRepoEmoji(mission.GitRepo)
	}
	// Blank mission (no repo, not adjutant)
	return "🦀"
}

// prependEmoji prepends an emoji with 2-space padding to a title.
// Returns the original title unchanged if emoji is empty.
func prependEmoji(emoji string, title string) string {
	if emoji == "" {
		return title
	}
	return emoji + "  " + title
}

// applyTmuxTitle applies a title to the terminal window for a mission, subject
// to a sole-pane guard. statusEmoji is "" except under a backend whose titles
// carry status.
func (s *Server) applyTmuxTitle(mission *database.Mission, title, statusEmoji string) {
	// No tmux pane registered -- mission is not running in tmux
	if mission.TmuxPane == nil || *mission.TmuxPane == "" {
		s.logger.Printf("Tmux reconcile [%s]: skipping — no tmux pane registered", mission.ShortID)
		return
	}

	paneID := *mission.TmuxPane

	emoji := resolveEmojiForMission(s.agencDirpath, mission, s.getConfig())
	truncatedTitle := composeWindowTitle(emoji, title, statusEmoji)

	// The backend applies the sole-pane guard: it only renames when this pane
	// is the sole pane in its window, so a side shell is never clobbered.
	applied, err := s.terminal.SetTitle(paneID, truncatedTitle)
	if err != nil {
		s.logger.Printf("Tmux reconcile [%s]: %v", mission.ShortID, err)
		return
	}
	if !applied {
		s.logger.Printf("Tmux reconcile [%s]: skipping — pane %%%s is not the sole pane in its window", mission.ShortID, paneID)
	}
}

// truncateTitle truncates a string to maxLen runes, appending an ellipsis if
// truncation occurs. Collapses internal whitespace first.
func truncateTitle(title string, maxLen int) string {
	collapsed := strings.Join(strings.Fields(title), " ")
	if utf8.RuneCountInString(collapsed) <= maxLen {
		return collapsed
	}
	runes := []rune(collapsed)
	return string(runes[:maxLen-1]) + "…"
}

// sessionField safely extracts a string field from a session, returning ""
// if the session is nil.
func sessionField(s *database.Session, fn func(*database.Session) string) string {
	if s == nil {
		return ""
	}
	return fn(s)
}

// extractRepoShortName extracts just the repository name from a canonical repo
// reference like "owner/repo" or "host/owner/repo". Returns just "repo".
func extractRepoShortName(gitRepo string) string {
	parts := strings.Split(gitRepo, "/")
	if len(parts) == 0 {
		return ""
	}
	return parts[len(parts)-1]
}
