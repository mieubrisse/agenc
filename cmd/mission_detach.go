package cmd

import (
	"fmt"
	"strings"

	"github.com/mieubrisse/stacktrace"
	"github.com/spf13/cobra"

	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/database"
	"github.com/odyssey/agenc/internal/server"
)

var missionDetachCmd = &cobra.Command{
	Use:   detachCmdStr + " [mission-id]",
	Short: "Detach a mission from the current tmux session",
	Long: `Detach a mission from the current tmux session.

Unlinks the mission's tmux window from your session. The mission keeps
running in the pool and can be re-attached later with 'agenc mission attach'.

Without arguments, opens an interactive fzf picker showing missions
linked to the current session.
With arguments, accepts a mission ID (short 8-char hex or full UUID).`,
	Args: cobra.ArbitraryArgs,
	RunE: runMissionDetach,
}

func init() {
	missionCmd.AddCommand(missionDetachCmd)
}

func runMissionDetach(cmd *cobra.Command, args []string) error {
	client, err := serverClient()
	if err != nil {
		return err
	}

	tmuxSession, callingPane := getCallerTarget()
	if tmuxSession == "" && callingPane == "" {
		return stacktrace.NewError(
			"mission detach could not resolve your tmux session "+
				"($%s unset and `tmux display-message` returned nothing) "+
				"and is not running in a Rex block ($%s unset). "+
				"If you're calling this from inside a Claude Code mission, "+
				"the bash sandbox is likely blocking the tmux socket — "+
				"retry with sandbox disabled.",
			config.CallingSessionNameEnvVar, rexBlockEnvVar)
	}

	input := strings.Join(args, " ")

	// When a mission ID is provided, resolve and detach directly without
	// calling ListMissions (which queries every wrapper over HTTP).
	if input != "" {
		if !looksLikeMissionID(input) {
			return stacktrace.NewError("not a valid mission ID: %s", input)
		}
		missionID, err := client.ResolveMissionID(input)
		if err != nil {
			return stacktrace.Propagate(err, "failed to resolve mission ID")
		}
		fmt.Printf("Detaching mission: %s\n", database.ShortID(missionID))
		if err := client.DetachMission(missionID, tmuxSession, callingPane); err != nil {
			return stacktrace.Propagate(err, "failed to detach mission")
		}
		return nil
	}

	// The picker filters by asking tmux which panes the session shows, so it
	// works only under tmux. Under Rex, detach takes a mission ID.
	if tmuxSession == "" {
		return stacktrace.NewError("the detach picker needs a tmux session; outside tmux, pass a mission ID: agenc mission detach <id>")
	}

	// No args: list linked missions and show fzf picker. The session resolved
	// above is also used to filter the picker entries.
	missions, err := client.ListMissions(server.ListMissionsRequest{})
	if err != nil {
		return stacktrace.Propagate(err, "failed to list missions")
	}

	linkedMissions := filterLinkedMissions(missions, tmuxSession)
	if len(linkedMissions) == 0 {
		return stacktrace.NewError("no missions linked to this tmux session")
	}

	entries := buildMissionPickerEntries(linkedMissions, 100)

	result, err := Resolve(input, Resolver[missionPickerEntry]{
		GetItems: func() ([]missionPickerEntry, error) { return entries, nil },
		FormatRow: func(e missionPickerEntry) []string {
			return []string{e.ShortID, e.LastPrompt, e.Session, e.Repo}
		},
		FzfPrompt:  "Select mission to detach: ",
		FzfHeaders: []string{"ID", "LAST PROMPT", "SESSION", "REPO"},
	})
	if err != nil {
		return err
	}

	if result.WasCancelled || len(result.Items) == 0 {
		return nil
	}

	missionID := result.Items[0].MissionID
	fmt.Printf("Detaching mission: %s\n", database.ShortID(missionID))

	if err := client.DetachMission(missionID, tmuxSession, callingPane); err != nil {
		return stacktrace.Propagate(err, "failed to detach mission")
	}

	return nil
}
