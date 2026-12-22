package cmd

import (
	"fmt"

	"github.com/mieubrisse/stacktrace"
	"github.com/spf13/cobra"

	"github.com/odyssey/agenc/internal/server"
	"github.com/odyssey/agenc/internal/tableprinter"
)

var repoWriteableCopyLsCmd = &cobra.Command{
	Use:   lsCmdStr,
	Short: "List configured writeable copies and their sync status",
	RunE:  runRepoWriteableCopyLs,
}

func init() {
	repoWriteableCopyCmd.AddCommand(repoWriteableCopyLsCmd)
}

func runRepoWriteableCopyLs(cmd *cobra.Command, args []string) error {
	client, err := serverClient()
	if err != nil {
		return err
	}

	copies, err := client.ListWriteableCopies()
	if err != nil {
		return stacktrace.Propagate(err, "failed to list writeable copies")
	}

	if len(copies) == 0 {
		fmt.Println("No writeable copies configured.")
		fmt.Println()
		fmt.Println("Configure one with:")
		fmt.Println("  agenc repo writeable-copy set <repo> <absolute-path>")
		return nil
	}

	tbl := tableprinter.NewTable("REPO", "PATH", "STATUS", "DETAIL")
	pausedCount := 0
	unsyncedCount := 0
	for _, c := range copies {
		statusDisplay, detail := formatWriteableCopyStatus(c)
		switch c.Status {
		case "paused":
			pausedCount++
		case "uncommitted", "unsynced":
			unsyncedCount++
		}
		tbl.AddRow(c.RepoName, c.Path, statusDisplay, detail)
	}
	tbl.Print()

	if pausedCount > 0 {
		fmt.Println()
		fmt.Printf("%d writeable copy needs attention. See:\n", pausedCount)
		fmt.Println("  agenc notification ls")
	}
	if unsyncedCount > 0 {
		fmt.Println()
		fmt.Printf("%d writeable copy not in step with its remote. This normally clears within a minute or two;\n", unsyncedCount)
		fmt.Println("a notification is posted if work stays uncommitted for more than 5 minutes.")
	}

	return nil
}

// formatWriteableCopyStatus returns the STATUS and DETAIL cells for a copy. A
// status it does not know is shown as it came, never as ok.
func formatWriteableCopyStatus(c server.WriteableCopyResponse) (status string, detail string) {
	switch c.Status {
	case "ok":
		return "✅ ok", "--"
	case "paused":
		return "⚠ paused", c.PausedReason
	case "missing":
		return "❌ missing", "path does not exist"
	default:
		return "⚠ " + c.Status, c.Detail
	}
}
