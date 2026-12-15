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

	// Stopping never runs setup: it only needs the PID and lock paths, and
	// setup would create the directory or prompt (or refuse, without a TTY).
	// A server whose directory was deleted under it cannot be found: its lock
	// file has no path any more, and the sweep only ever stops servers holding
	// this directory's lock, never another directory's (issue #73).
	_, statErr := os.Stat(agencDirpath)
	dirMissing := os.IsNotExist(statErr)

	pidFilepath := config.GetServerPIDFilepath(agencDirpath)
	lockFilepath := config.GetServerLockFilepath(agencDirpath)

	// Always run StopServer — it handles missing/stale PID files gracefully
	// and sweeps for this directory's other server processes regardless.
	if err := server.StopServer(pidFilepath, lockFilepath); err != nil {
		return err
	}

	if dirMissing {
		fmt.Printf("No AgenC directory at %s; nothing to stop.\n", agencDirpath)
		return nil
	}

	fmt.Println("Server stopped.")
	return nil
}
