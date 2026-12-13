package cmd

import (
	"github.com/spf13/cobra"

	"github.com/odyssey/agenc/internal/rex"
)

var rexUninjectCmd = &cobra.Command{
	Use:   uninjectCmdStr,
	Short: "Remove AgenC keybindings from the Rex config",
	Long: `Remove what "agenc rex inject" added to the Rex config, and nothing else.

Takes AgenC's marked block out of init.lua, restoring the rest of the file
byte for byte, and deletes agenc.lua. The Rex config directory is removed too
when that leaves it empty; a directory holding anything else stays. init.lua is deleted only when inject
created it and it still holds nothing but the block. An agenc.lua that AgenC
did not write is left in place. If init.lua is a symlink that still holds
the block, uninject changes nothing and prints the lines to remove from the
file the link points to.

Afterwards the Rex config is reloaded, except under AGENC_TEST_ENV, where
uninject also refuses any init.lua outside the AgenC directory.`,
	Args: cobra.NoArgs,
	RunE: runRexUninject,
}

func init() {
	rexCmd.AddCommand(rexUninjectCmd)
}

func runRexUninject(cmd *cobra.Command, args []string) error {
	silenceCobraErrors(cmd)
	return reportRexFailure(cmd, runRexUninjectInner(cmd))
}

func runRexUninjectInner(cmd *cobra.Command) error {
	agencDirpath, initPath, err := rexInjectPaths()
	if err != nil {
		return err
	}
	return rex.Uninject(cmd.OutOrStdout(), initPath, agencDirpath, rex.NewConfigTool())
}
