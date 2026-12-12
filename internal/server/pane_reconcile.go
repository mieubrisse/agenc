package server

import (
	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/database"
)

// reconcilePaneIDs clears all stored tmux pane IDs and repopulates them by
// matching running wrapper PIDs against the actual panes in the agenc-pool
// tmux session. This runs synchronously on server startup before the HTTP
// server begins accepting requests.
//
// After this function returns, every active mission's tmux_pane is either:
//   - set to the correct pane ID (wrapper is alive and has a pool pane), or
//   - NULL (wrapper is not running, or pool session doesn't exist)
func (s *Server) reconcilePaneIDs() {
	// Step 1: Clear all stored pane IDs
	if err := s.db.ClearAllTmuxPanes(); err != nil {
		s.logger.Printf("Warning: failed to clear tmux panes on startup: %v", err)
		return
	}

	// Step 2: Query agenc-pool for (paneID, panePID) pairs
	poolPanes, err := s.terminal.ListMissionPanes(true)
	if err != nil {
		s.logger.Printf("Pane reconciliation: pool session not available (%v), skipping", err)
		return
	}

	if len(poolPanes) == 0 {
		s.logger.Printf("Pane reconciliation: no panes in pool, nothing to reconcile")
		return
	}

	// Step 3: Build PID -> paneID lookup from tmux
	pidToPaneID := make(map[int]string, len(poolPanes))
	for _, pp := range poolPanes {
		pidToPaneID[pp.PID] = pp.PaneID
	}

	// Step 4: For each active mission, check if its wrapper PID matches a pool pane
	missions, err := s.db.ListMissions(database.ListMissionsParams{IncludeArchived: false})
	if err != nil {
		s.logger.Printf("Warning: failed to list missions for pane reconciliation: %v", err)
		return
	}

	reconciled := 0
	for _, m := range missions {
		pidFilepath := config.GetMissionPIDFilepath(s.agencDirpath, m.ID)
		pid, err := ReadPID(pidFilepath)
		if err != nil || pid == 0 || !IsProcessRunning(pid) {
			continue
		}

		paneID, found := pidToPaneID[pid]
		if !found {
			continue
		}

		if err := s.db.SetTmuxPane(m.ID, paneID); err != nil {
			s.logger.Printf("Warning: failed to set pane for mission %s: %v", database.ShortID(m.ID), err)
			continue
		}
		reconciled++
	}

	s.logger.Printf("Pane reconciliation: matched %d missions to pool panes", reconciled)
}
