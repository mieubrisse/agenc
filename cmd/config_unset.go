package cmd

import (
	"fmt"

	"github.com/mieubrisse/stacktrace"
	"github.com/spf13/cobra"

	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/rex"
	"github.com/odyssey/agenc/internal/tmux"
)

var configUnsetCmd = &cobra.Command{
	Use:   "unset <key>",
	Short: "Unset a config value",
	Long: `Unset a configuration key in config.yml, reverting it to the default value.

Supported keys:
  attachedMissionLimit                       Max missions attachable to non-pool tmux sessions concurrently (unset removes the cap)
  claudeBinary                               Absolute path of the claude binary, for when the server cannot find claude on PATH (a leading ~/ is allowed; unset = search PATH, then known install locations)
  paletteTmuxKeybinding                      Raw bind-key args for the command palette (default: "-n C-y")
  shellPathMode                              How the server asks your shell for PATH at start: "interactive" (default), "login" or "off"; read at server start: run 'agenc server stop' to apply
  terminalBackend                            Terminal multiplexer for mission windows: "tmux" or "rex" (default: "tmux"); read at server start: before switching, stop running missions with 'agenc mission stop' (a detached mission's window still lives in the old backend), then run 'agenc server stop'
  tmuxWindowTitle.busyBackgroundColor        Background color for window tab when Claude is working (default: "colour018", empty = disable)
  tmuxWindowTitle.busyForegroundColor        Foreground color for window tab when Claude is working (default: "", empty = disable)
  tmuxWindowTitle.attentionBackgroundColor   Background color for window tab when Claude needs attention (default: "colour136", empty = disable)
  tmuxWindowTitle.attentionForegroundColor   Foreground color for window tab when Claude needs attention (default: "", empty = disable)`,
	Args: cobra.ExactArgs(1),
	RunE: runConfigUnset,
}

func init() {
	configCmd.AddCommand(configUnsetCmd)
}

func runConfigUnset(cmd *cobra.Command, args []string) error {
	agencDirpath, err := ensureConfigured()
	if err != nil {
		return err
	}

	release, err := config.AcquireConfigLock(agencDirpath)
	if err != nil {
		return stacktrace.Propagate(err, "failed to acquire config lock")
	}
	defer release()

	cfg, cm, err := config.ReadAgencConfig(agencDirpath)
	if err != nil {
		return stacktrace.Propagate(err, "failed to read config")
	}

	key := args[0]

	if err := unsetConfigValue(cfg, key); err != nil {
		return err
	}

	if err := config.WriteAgencConfig(agencDirpath, cfg, cm); err != nil {
		return stacktrace.Propagate(err, "failed to write config")
	}

	fmt.Printf("%s unset (reverted to default)\n", key)

	if key == "shellPathMode" {
		fmt.Println("The server reads shellPathMode at start. Run 'agenc server stop' for it to take effect.")
	}

	if key == "terminalBackend" {
		if advice := rexUninjectAdvice(agencDirpath, ""); advice != "" {
			fmt.Println(advice)
		}
	}

	if isTmuxKeybindingKey(key) {
		if err := tmux.RefreshKeybindings(agencDirpath); err != nil {
			fmt.Printf("Warning: failed to reload tmux keybindings: %v\n", err)
		}
		if err := rex.RefreshIfInstalled(agencDirpath); err != nil {
			fmt.Printf("Warning: failed to reload Rex keybindings: %v\n", err)
		}
	}

	return nil
}

// unsetConfigValue removes a config value by setting it to the zero value.
func unsetConfigValue(cfg *config.AgencConfig, key string) error {
	switch key {
	case "attachedMissionLimit":
		cfg.AttachedMissionLimit = nil
		return nil
	case "claudeBinary":
		cfg.ClaudeBinary = ""
		return nil
	case "paletteTmuxKeybinding":
		cfg.PaletteTmuxKeybinding = ""
		return nil
	case "shellPathMode":
		cfg.ShellPathMode = ""
		return nil
	case "terminalBackend":
		cfg.TerminalBackend = ""
		return nil
	case "tmuxWindowTitle.busyBackgroundColor",
		"tmuxWindowTitle.busyForegroundColor",
		"tmuxWindowTitle.attentionBackgroundColor",
		"tmuxWindowTitle.attentionForegroundColor":
		setTmuxWindowTitleField(cfg, key, nil)
		return nil
	default:
		return stacktrace.NewError(
			"unknown config key '%s'; supported keys: %s",
			key, formatSupportedKeys(),
		)
	}
}
