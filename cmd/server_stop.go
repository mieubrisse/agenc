package cmd

import (
	"fmt"
	"os"

	"github.com/mieubrisse/stacktrace"
	"github.com/spf13/cobra"

	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/server"
)

var serverStopCmd = &cobra.Command{
	Use:   stopCmdStr,
	Short: "Stop the AgenC server",
	RunE:  runServerStop,
}

func init() {
	serverCmd.AddCommand(serverStopCmd)
}

func runServerStop(cmd *cobra.Command, args []string) error {
	agencDirpath, err := config.GetAgencDirpath()
	if err != nil {
		return stacktrace.Propagate(err, "failed to get agenc directory path")
	}

	// Stopping never runs setup: it only needs the PID path, and setup would
	// create the directory or prompt (or refuse, without a TTY). A server whose
	// directory was deleted under it is still swept, because StopServer copes
	// with a missing PID file.
	_, statErr := os.Stat(agencDirpath)
	dirMissing := os.IsNotExist(statErr)

	pidFilepath := config.GetServerPIDFilepath(agencDirpath)

	// Always run StopServer — it handles missing/stale PID files gracefully
	// and sweeps for orphaned server processes regardless.
	if err := server.StopServer(pidFilepath); err != nil {
		return err
	}

	if dirMissing {
		fmt.Printf("No AgenC directory at %s; stopped any other server started from this agenc binary.\n", agencDirpath)
		return nil
	}

	fmt.Println("Server stopped.")
	return nil
}
