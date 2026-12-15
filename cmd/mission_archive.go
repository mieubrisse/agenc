package cmd

import (
	"fmt"

	"github.com/mieubrisse/stacktrace"
	"github.com/odyssey/agenc/internal/database"
	"github.com/odyssey/agenc/internal/server"
	"github.com/spf13/cobra"
)

var missionArchiveCmd = &cobra.Command{
	Use:   archiveCmdStr + " [mission-id...]",
	Short: "Stop and archive one or more missions",
	Long: `Stop and archive one or more missions.

Without arguments, opens an interactive fzf picker showing active missions.
With arguments, accepts one or more mission IDs (short 8-char hex or full UUID).
Every ID is archived; one that fails is reported and the rest still run.`,
	Args: cobra.ArbitraryArgs,
	RunE: runMissionArchive,
}

func init() {
	missionCmd.AddCommand(missionArchiveCmd)
}

func runMissionArchive(cmd *cobra.Command, args []string) error {
	client, err := serverClient()
	if err != nil {
		return err
	}

	if len(args) > 0 {
		return forEachMissionID(client, args, "archived", func(missionID string) error {
			if err := client.ArchiveMission(missionID); err != nil {
				return stacktrace.Propagate(err, "failed to archive")
			}
			fmt.Printf("Archived mission: %s\n", database.ShortID(missionID))
			return nil
		})
	}

	missions, err := client.ListMissions(server.ListMissionsRequest{})
	if err != nil {
		return stacktrace.Propagate(err, "failed to list missions")
	}

	if len(missions) == 0 {
		fmt.Println("No active missions to archive.")
		return nil
	}

	entries := buildMissionPickerEntries(missions, defaultPromptMaxLen)

	result, err := Resolve("", Resolver[missionPickerEntry]{
		GetItems: func() ([]missionPickerEntry, error) { return entries, nil },
		FormatRow: func(e missionPickerEntry) []string {
			return []string{e.ShortID, e.LastPrompt, e.Session, e.Repo}
		},
		FzfPrompt:   "Select missions to archive (TAB to multi-select): ",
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
		if err := client.ArchiveMission(entry.MissionID); err != nil {
			return stacktrace.Propagate(err, "failed to archive mission %s", entry.ShortID)
		}
		fmt.Printf("Archived mission: %s\n", entry.ShortID)
	}
	return nil
}
