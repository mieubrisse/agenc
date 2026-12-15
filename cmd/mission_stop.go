package cmd

import (
	"fmt"

	"github.com/mieubrisse/stacktrace"
	"github.com/spf13/cobra"

	"github.com/odyssey/agenc/internal/database"
	"github.com/odyssey/agenc/internal/server"
)

var missionStopCmd = &cobra.Command{
	Use:   stopCmdStr + " [mission-id...]",
	Short: "Stop one or more mission wrapper processes",
	Long: `Stop one or more mission wrapper processes.

Without arguments, opens an interactive fzf picker showing running missions.
With arguments, accepts one or more mission IDs (short 8-char hex or full UUID).
Every ID is stopped; one that fails is reported and the rest still run.`,
	Args: cobra.ArbitraryArgs,
	RunE: runMissionStop,
}

func init() {
	missionCmd.AddCommand(missionStopCmd)
}

func runMissionStop(cmd *cobra.Command, args []string) error {
	client, err := serverClient()
	if err != nil {
		return err
	}

	// With arguments, act on each one directly without calling ListMissions
	// (which queries every wrapper over HTTP).
	if len(args) > 0 {
		return forEachMissionID(client, args, "stopped", func(missionID string) error {
			if err := client.StopMission(missionID); err != nil {
				return stacktrace.Propagate(err, "failed to stop")
			}
			fmt.Printf("Mission '%s' stopped.\n", database.ShortID(missionID))
			return nil
		})
	}

	// No args: list running missions and show fzf picker
	missions, err := client.ListMissions(server.ListMissionsRequest{})
	if err != nil {
		return stacktrace.Propagate(err, "failed to list missions")
	}

	runningMissions := filterRunningMissions(missions)
	if len(runningMissions) == 0 {
		fmt.Println("No running missions to stop.")
		return nil
	}

	entries := buildMissionPickerEntries(runningMissions, defaultPromptMaxLen)

	result, err := Resolve("", Resolver[missionPickerEntry]{
		GetItems: func() ([]missionPickerEntry, error) { return entries, nil },
		FormatRow: func(e missionPickerEntry) []string {
			return []string{e.ShortID, e.LastPrompt, e.Session, e.Repo}
		},
		FzfPrompt:   "Select missions to stop (TAB to multi-select): ",
		FzfHeaders:  []string{"ID", "LAST PROMPT", "SESSION", "REPO"},
		MultiSelect: true,
	})
	if err != nil {
		return err
	}

	if result.WasCancelled || len(result.Items) == 0 {
		return nil
	}

	for _, entry := range result.Items {
		if err := client.StopMission(entry.MissionID); err != nil {
			return stacktrace.Propagate(err, "failed to stop mission %s", entry.ShortID)
		}
		fmt.Printf("Mission '%s' stopped.\n", database.ShortID(entry.MissionID))
	}
	return nil
}
