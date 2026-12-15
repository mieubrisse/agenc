package cmd

import (
	"fmt"

	"github.com/mieubrisse/stacktrace"
	"github.com/spf13/cobra"

	"github.com/odyssey/agenc/internal/database"
	"github.com/odyssey/agenc/internal/server"
)

var missionRmCmd = &cobra.Command{
	Use:   rmCmdStr + " [mission-id...]",
	Short: "Stop and permanently remove one or more missions",
	Long: `Stop and permanently remove one or more missions.

Without arguments, opens an interactive fzf picker showing all missions.
With arguments, accepts one or more mission IDs (short 8-char hex or full UUID).
Every ID is removed; one that fails is reported and the rest still run.`,
	Args: cobra.ArbitraryArgs,
	RunE: runMissionRm,
}

func init() {
	missionCmd.AddCommand(missionRmCmd)
}

func runMissionRm(cmd *cobra.Command, args []string) error {
	client, err := serverClient()
	if err != nil {
		return err
	}

	if len(args) > 0 {
		return forEachMissionID(client, args, "removed", func(missionID string) error {
			if err := client.DeleteMission(missionID); err != nil {
				return stacktrace.Propagate(err, "failed to remove")
			}
			fmt.Printf("Removed mission: %s\n", database.ShortID(missionID))
			return nil
		})
	}

	missions, err := client.ListMissions(server.ListMissionsRequest{IncludeArchived: true})
	if err != nil {
		return stacktrace.Propagate(err, "failed to list missions")
	}

	if len(missions) == 0 {
		fmt.Println("No missions to remove.")
		return nil
	}

	entries := buildMissionPickerEntries(missions, defaultPromptMaxLen)

	result, err := Resolve("", Resolver[missionPickerEntry]{
		GetItems: func() ([]missionPickerEntry, error) { return entries, nil },
		FormatRow: func(e missionPickerEntry) []string {
			return []string{e.ShortID, e.LastPrompt, e.Status, e.Session, e.Repo}
		},
		FzfPrompt:   "Select missions to remove (TAB to multi-select): ",
		FzfHeaders:  []string{"ID", "LAST PROMPT", "STATUS", "SESSION", "REPO"},
		MultiSelect: true,
	})
	if err != nil {
		return err
	}

	if result.WasCancelled || len(result.Items) == 0 {
		return nil
	}

	for _, entry := range result.Items {
		if err := client.DeleteMission(entry.MissionID); err != nil {
			return stacktrace.Propagate(err, "failed to remove mission %s", entry.ShortID)
		}
		fmt.Printf("Removed mission: %s\n", database.ShortID(entry.MissionID))
	}
	return nil
}
