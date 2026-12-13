package cmd

import (
	"github.com/spf13/cobra"
)

var rexCmd = &cobra.Command{
	Use:   rexCmdStr,
	Short: "Manage AgenC's Rex integration",
}

func init() {
	rootCmd.AddCommand(rexCmd)
}
