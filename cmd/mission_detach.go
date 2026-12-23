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
	Short: "Detach a mission from the current session",
	Long: `Detach a mission from the current session.

Unlinks the mission's terminal window from your session. The mission keeps
running in the pool and can be re-attached later with 'agenc mission attach'.

Run from the pool session itself, on a mission no other session shows, it fails
and says so, because the window is already where detaching would put it.
It also fails when your terminal is running but cannot say which sessions show
the mission, or, without arguments, which missions your session shows.

Without arguments, opens an interactive fzf picker showing missions
shown in the current session.
With arguments, accepts a mission ID (short 8-char hex or full UUID).`,
	Args: cobra.ArbitraryArgs,
	RunE: runMissionDetach,
}

func init() {
	missionCmd.AddCommand(missionDetachCmd)
}

// detachPickerMissions returns the running missions the caller's session
// shows. With a tmux session it lists everything and narrows with tmuxFilter
// (unchanged behaviour); otherwise it sends the calling Rex block and the
// server decides which missions the session shows.
func detachPickerMissions(
	list func(server.ListMissionsRequest) ([]*database.Mission, error),
	tmuxSession string,
	callingPane string,
	tmuxFilter func([]*database.Mission, string) ([]*database.Mission, error),
) ([]*database.Mission, error) {
	if tmuxSession != "" {
		missions, err := list(server.ListMissionsRequest{})
		if err != nil {
			return nil, stacktrace.Propagate(err, "failed to list missions")
		}
		return tmuxFilter(missions, tmuxSession)
	}
	if callingPane == "" {
		return nil, stacktrace.NewError("cannot list missions without a tmux session or a calling pane")
	}
	missions, err := list(server.ListMissionsRequest{ShownWithPane: callingPane})
	if err != nil {
		return nil, stacktrace.Propagate(err, "failed to list missions")
	}
	var running []*database.Mission
	for _, m := range missions {
		if isMissionRunning(getMissionStatus(m.ID, m.Status, m.ClaudeState)) {
			running = append(running, m)
		}
	}
	return running, nil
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

	// No args: list the missions this session shows and pick one. Under tmux
	// the CLI filters with tmux; under Rex the server resolves the caller's
	// session from the block ID.
	linkedMissions, err := detachPickerMissions(client.ListMissions, tmuxSession, callingPane, filterLinkedMissions)
	if err != nil {
		return err
	}
	if len(linkedMissions) == 0 {
		if tmuxSession == "" {
			return stacktrace.NewError("no missions shown in this session")
		}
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
