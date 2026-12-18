package cmd

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/mieubrisse/stacktrace"
	"github.com/spf13/cobra"

	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/rex"
	"github.com/odyssey/agenc/internal/shellpath"
	"github.com/odyssey/agenc/internal/tmux"
)

var configSetCmd = &cobra.Command{
	Use:   setCmdStr + " <key> <value>",
	Short: "Set a config value",
	Long: `Set a configuration key.

Supported keys:
  attachedMissionLimit                       Max missions attachable to non-pool tmux sessions concurrently (positive integer; unset = no cap)
  claudeArgs                                   Claude Code flags every mission starts with, ahead of its own (comma-separated, e.g., "--model,opus,--chrome"; empty to clear); a default model goes here
  claudeBinary                               Absolute path of the claude binary, for when the server cannot find claude on PATH (a leading ~/ is allowed; unset = search PATH, then known install locations)
  claudeCodeOAuthToken                       Claude Code OAuth token (stored in secure token file, not config.yml); prefer 'agenc token set/clear'
  paletteTmuxKeybinding                      Raw bind-key args for the command palette (default: "-n C-y")
  sessionTitleMaxWords                       Max words in auto-generated session titles (default: 15; range: 3-50)
  shellPathMode                              How the server asks your shell for PATH at start: "interactive" (default), "login" or "off"; read at server start: run 'agenc server stop' to apply
  terminalBackend                            Terminal multiplexer for mission windows: "tmux" or "rex" (default: "tmux"); read at server start: before switching, stop running missions with 'agenc mission stop' (a detached mission's window still lives in the old backend), then run 'agenc server stop'
  tmuxWindowTitle.busyBackgroundColor        Background color for window tab when Claude is working (default: "colour018", empty = disable)
  tmuxWindowTitle.busyForegroundColor        Foreground color for window tab when Claude is working (default: "", empty = disable)
  tmuxWindowTitle.attentionBackgroundColor   Background color for window tab when Claude needs attention (default: "colour136", empty = disable)
  tmuxWindowTitle.attentionForegroundColor   Foreground color for window tab when Claude needs attention (default: "", empty = disable)

The paletteTmuxKeybinding value is inserted verbatim after "bind-key" in the
tmux config. By default ("-n C-y") Ctrl-y opens the palette anywhere, with no
prefix. To put it in the agenc key table instead, reached via prefix + a, use
"-T agenc KEY". For example:

  agenc config set paletteTmuxKeybinding "-T agenc k"

This opens the palette with prefix + a, then k.

Window coloring examples:

  # Set background to red when Claude is busy
  agenc config set tmuxWindowTitle.busyBackgroundColor red

  # Set foreground to white when Claude is busy
  agenc config set tmuxWindowTitle.busyForegroundColor white

  # Use tmux color numbers (see 'tmux list-colors')
  agenc config set tmuxWindowTitle.attentionBackgroundColor colour220

  # Disable busy background coloring
  agenc config set tmuxWindowTitle.busyBackgroundColor ""

  # Disable attention foreground coloring
  agenc config set tmuxWindowTitle.attentionForegroundColor ""`,
	Args: cobra.ExactArgs(2),
	RunE: runConfigSet,
}

func init() {
	configCmd.AddCommand(configSetCmd)
}

func runConfigSet(cmd *cobra.Command, args []string) error {
	agencDirpath, err := ensureConfigured()
	if err != nil {
		return err
	}

	key := args[0]
	value := args[1]

	// claudeCodeOAuthToken is stored in a dedicated token file, not config.yml.
	if key == "claudeCodeOAuthToken" {
		if err := config.WriteOAuthToken(agencDirpath, value); err != nil {
			return stacktrace.Propagate(err, "failed to write OAuth token")
		}
		if value == "" {
			fmt.Println("claudeCodeOAuthToken cleared (token file removed)")
		} else {
			fmt.Println("claudeCodeOAuthToken = (set)")
		}
		return nil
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

	if err := setConfigValue(cfg, key, value); err != nil {
		return err
	}

	if err := config.WriteAgencConfig(agencDirpath, cfg, cm); err != nil {
		return stacktrace.Propagate(err, "failed to write config")
	}

	fmt.Printf("%s = %s\n", key, value)

	if key == "shellPathMode" {
		fmt.Println("The server reads shellPathMode at start. Run 'agenc server stop' for it to take effect.")
	}

	if key == "terminalBackend" {
		fmt.Println("The server reads terminalBackend at start. Before switching, stop running missions with 'agenc mission stop' (a detached mission's window still lives in the old backend; stopped missions resume in the new one when attached), then run 'agenc server stop' for it to take effect.")
		if advice := rexUninjectAdvice(agencDirpath, value); advice != "" {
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

// isTmuxKeybindingKey returns true if the config key affects tmux keybindings
// and should trigger a keybindings refresh.
func isTmuxKeybindingKey(key string) bool {
	return key == "paletteTmuxKeybinding"
}

// setConfigValue applies a string value to the named config key, performing
// type conversion and validation as needed.
func setConfigValue(cfg *config.AgencConfig, key, value string) error {
	switch key {
	case "attachedMissionLimit":
		n, err := strconv.Atoi(value)
		if err != nil {
			return stacktrace.NewError(
				"attachedMissionLimit must be an integer, got %q", value,
			)
		}
		if err := config.ValidateAttachedMissionLimit(n); err != nil {
			return err
		}
		cfg.AttachedMissionLimit = &n
		return nil
	case "claudeArgs":
		if value == "" {
			cfg.ClaudeArgs = nil
		} else {
			parts := strings.Split(value, ",")
			args := make([]string, 0, len(parts))
			for _, p := range parts {
				if s := strings.TrimSpace(p); s != "" {
					args = append(args, s)
				}
			}
			cfg.ClaudeArgs = args
		}
		return nil
	case "claudeBinary":
		if err := config.ValidateClaudeBinary(value); err != nil {
			return err
		}
		cfg.ClaudeBinary = value
		return nil
	case "paletteTmuxKeybinding":
		cfg.PaletteTmuxKeybinding = value
		return nil
	case "sessionTitleMaxWords":
		n, err := strconv.Atoi(value)
		if err != nil {
			return stacktrace.NewError(
				"sessionTitleMaxWords must be an integer, got %q", value,
			)
		}
		if err := config.ValidateSessionTitleMaxWords(n); err != nil {
			return err
		}
		cfg.SessionTitleMaxWords = n
		return nil
	case "shellPathMode":
		if _, err := shellpath.ParseMode(value); err != nil {
			return stacktrace.Propagate(err, "invalid value for shellPathMode")
		}
		cfg.ShellPathMode = value
		return nil
	case "terminalBackend":
		if err := config.ValidateTerminalBackend(value); err != nil {
			return err
		}
		cfg.TerminalBackend = value
		return nil
	case "tmuxWindowTitle.busyBackgroundColor",
		"tmuxWindowTitle.busyForegroundColor",
		"tmuxWindowTitle.attentionBackgroundColor",
		"tmuxWindowTitle.attentionForegroundColor":
		setTmuxWindowTitleField(cfg, key, &value)
		return nil
	default:
		return stacktrace.NewError(
			"unknown config key '%s'; supported keys: %s",
			key, formatSupportedKeys(),
		)
	}
}

// setTmuxWindowTitleField sets a field on the TmuxWindowTitle config,
// initializing the struct if needed.
func setTmuxWindowTitleField(cfg *config.AgencConfig, key string, value *string) {
	if cfg.TmuxWindowTitle == nil {
		cfg.TmuxWindowTitle = &config.TmuxWindowTitleConfig{}
	}
	switch key {
	case "tmuxWindowTitle.busyBackgroundColor":
		cfg.TmuxWindowTitle.BusyBackgroundColor = value
	case "tmuxWindowTitle.busyForegroundColor":
		cfg.TmuxWindowTitle.BusyForegroundColor = value
	case "tmuxWindowTitle.attentionBackgroundColor":
		cfg.TmuxWindowTitle.AttentionBackgroundColor = value
	case "tmuxWindowTitle.attentionForegroundColor":
		cfg.TmuxWindowTitle.AttentionForegroundColor = value
	}
}
