package cmd

import (
	"fmt"
	"strings"

	"github.com/mieubrisse/stacktrace"
	"github.com/spf13/cobra"

	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/rex"
)

var rexInjectCmd = &cobra.Command{
	Use:   injectCmdStr,
	Short: "Install AgenC keybindings into the Rex config",
	Long: `Install AgenC's keybindings and command palette into Rex.

Writes agenc.lua beside Rex's init.lua and adds one marked block to init.lua
that loads it with require("agenc"). init.lua is created only if it does not
exist; anything else in it is left exactly as it is. Rex's init.lua is
REX_CONFIG when set, otherwise $XDG_CONFIG_HOME/rex/init.lua, otherwise
~/.config/rex/init.lua.

The keys come from paletteTmuxKeybinding and each palette command's
tmuxKeybinding, translated to Rex key names. A key Rex cannot bind, or a
command that cannot run under Rex, is skipped and the reason printed.
Rex bindings apply in every Rex terminal, not only AgenC's, so inject lists
each key it binds and those keys stop reaching the program running there.

After writing, inject runs "rex config check" on init.lua. If the check
reports an error, both files are put back as they were and Rex is not
reloaded. Otherwise inject reloads the Rex config and confirms through
"rex keymap" that the server picked up the bindings. Running inject again
changes nothing unless the keybindings changed.

inject refuses to overwrite an agenc.lua it did not write, and never writes
through a symlinked init.lua: if init.lua is a symlink, add the block it
prints to the file the link points to, then run inject again.

inject refuses unless terminalBackend is rex: Rex applies its bindings before
tmux sees the key, so under the tmux backend they would take Ctrl+Y and the
others away from tmux running inside Rex. Switching terminalBackend away from
rex while the keybindings are installed prints a reminder to run uninject.

Under AGENC_TEST_ENV, inject refuses any init.lua outside the AgenC
directory and never reloads Rex.

agenc.lua pins the path of the agenc binary that ran inject and its PATH,
because the Rex server runs actions with a minimal PATH. Config commands
that change keybindings regenerate only the bindings and keep those pinned
values; run inject again to re-pin them, for example after moving agenc.
REX_CONFIG must be an absolute path.

Remove everything inject added with "agenc rex uninject".`,
	Args: cobra.NoArgs,
	RunE: runRexInject,
}

func init() {
	rexCmd.AddCommand(rexInjectCmd)
}

func runRexInject(cmd *cobra.Command, args []string) error {
	silenceCobraErrors(cmd)
	return reportRexFailure(cmd, runRexInjectInner(cmd))
}

// silenceCobraErrors is called from RunE, so only failures of the command
// itself are printed by reportRexFailure as one plain line; flag and argument
// errors happen before RunE and keep cobra's own output.
func silenceCobraErrors(cmd *cobra.Command) {
	cmd.SilenceErrors = true
}

// reportRexFailure prints err as the one plain line a person needs and
// returns it, so the process still exits 1. It keeps the whole message chain,
// without Go frames: inject's failures say what was attempted and whether the
// user's files were put back, and the root cause alone loses that.
func reportRexFailure(cmd *cobra.Command, err error) error {
	if err != nil {
		fmt.Fprintln(cmd.ErrOrStderr(), strings.Join(strings.Fields(fmt.Sprintf("%#s", err)), " "))
	}
	return err
}

func runRexInjectInner(cmd *cobra.Command) error {
	agencDirpath, initPath, err := rexInjectPaths()
	if err != nil {
		return err
	}
	if err := requireRexBackend(agencDirpath); err != nil {
		return err
	}
	return rex.Inject(cmd.OutOrStdout(), initPath, agencDirpath, rex.NewConfigTool())
}

// requireRexBackend refuses inject unless terminalBackend is rex. Rex applies
// its config bindings before the program in the tab sees the key, so under
// the tmux backend they would swallow the same keys tmux is waiting for.
func requireRexBackend(agencDirpath string) error {
	backend, err := config.ReadTerminalBackend(agencDirpath)
	if err != nil {
		return err
	}
	if backend == config.TerminalBackendRex {
		return nil
	}
	if backend == "" {
		backend = config.TerminalBackendTmux
	}
	return stacktrace.NewError("terminalBackend is %q, so agenc rex inject would take keys such as Ctrl+Y away from tmux running inside Rex. Switch first: agenc config set terminalBackend rex, then agenc server stop, then run agenc rex inject again", backend)
}

// rexUninjectAdvice is the line to print after terminalBackend changes to
// newBackend ("" for unset, which means tmux): when it is no longer rex and
// AgenC's keybindings are still installed in Rex, they must be removed. It
// is empty when nothing needs saying.
func rexUninjectAdvice(agencDirpath, newBackend string) string {
	if newBackend == config.TerminalBackendRex || !rex.Installed(agencDirpath) {
		return ""
	}
	return "AgenC's keybindings are still installed in Rex and will take keys such as Ctrl+Y away from tmux running inside Rex. Run 'agenc rex uninject' to remove them."
}

// rexInjectPaths resolves the AgenC directory and the Rex init.lua.
func rexInjectPaths() (agencDirpath, initPath string, err error) {
	agencDirpath, err = config.GetAgencDirpath()
	if err != nil {
		return "", "", stacktrace.Propagate(err, "failed to resolve agenc directory")
	}
	initPath, err = rex.CurrentRexConfigFilepath()
	if err != nil {
		return "", "", err
	}
	return agencDirpath, initPath, nil
}
