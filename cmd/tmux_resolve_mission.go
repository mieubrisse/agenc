package cmd

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/database"
	"github.com/odyssey/agenc/internal/server"
	"github.com/spf13/cobra"
)

var tmuxResolveMissionCmd = &cobra.Command{
	Use:   resolveMissionCmdStr + " <pane-id>",
	Short: "Resolve a tmux pane to its mission UUID",
	Long: `Looks up which mission is running in the given tmux pane.

Prints the mission UUID to stdout if found, or prints nothing if no active
mission is associated with the pane. Always exits with code 0.

This command is used internally by tmux keybindings to determine the focused
mission.`,
	Args: cobra.ExactArgs(1),
	RunE: runTmuxResolveMission,
}

func init() {
	tmuxCmd.AddCommand(tmuxResolveMissionCmd)
}

func runTmuxResolveMission(cmd *cobra.Command, args []string) error {
	fmt.Print(resolveMissionUUIDForPane(args[0]))
	return nil
}

// resolveMissionUUIDForPane returns the UUID of the active mission running in
// the given terminal pane, or "" when there is none or it cannot be looked up.
// paneID is a tmux pane ("%42" or "42") or a Rex block ("block:<uuid>"), the
// two forms the server stores in missions.tmux_pane. The server resolves it;
// the database is read directly only when the server cannot be reached.
func resolveMissionUUIDForPane(paneID string) string {
	// Normalize: strip leading "%" if present. $TMUX_PANE includes it (%42),
	// but tmux format variables like #{pane_id} omit it (42). The database
	// stores just the number. A Rex block ID has no "%" and passes unchanged.
	paneID = strings.TrimPrefix(paneID, "%")
	if paneID == "" {
		return ""
	}

	dirpath, err := config.GetAgencDirpath()
	if err != nil {
		return "" // no mission
	}

	// Try the server first
	socketFilepath := config.GetServerSocketFilepath(dirpath)
	client := server.NewClient(socketFilepath)
	var responses []server.MissionResponse
	if err := client.Get("/missions?tmux_pane="+url.QueryEscape(paneID), &responses); err == nil {
		if len(responses) > 0 {
			return responses[0].ID
		}
		return ""
	}

	// Fall back to direct database access
	dbFilepath := config.GetDatabaseFilepath(dirpath)
	db, err := database.Open(dbFilepath)
	if err != nil {
		return "" // no mission
	}
	defer db.Close()

	mission, err := db.GetMissionByTmuxPane(paneID)
	if err != nil || mission == nil {
		return "" // not found
	}
	return mission.ID
}
