package cmd

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/mieubrisse/stacktrace"
	"github.com/spf13/cobra"

	"github.com/odyssey/agenc/internal/config"
)

// supportedConfigKeys lists all keys accepted by 'config get' and 'config set'.
var supportedConfigKeys = []string{
	"attachedMissionLimit",
	"claudeArgs",
	"claudeBinary",
	"claudeCodeOAuthToken",
	"paletteTmuxKeybinding",
	"sessionTitleMaxWords",
	"shellPathMode",
	"terminalBackend",
	"tmuxWindowTitle.busyBackgroundColor",
	"tmuxWindowTitle.busyForegroundColor",
	"tmuxWindowTitle.attentionBackgroundColor",
	"tmuxWindowTitle.attentionForegroundColor",
}

var configGetCmd = &cobra.Command{
	Use:   getCmdStr + " <key>",
	Short: "Get a config value",
	Long: `Get the current value of a configuration key.

Prints "unset" if the key has not been explicitly set.

Supported keys:
  attachedMissionLimit                       Max missions attachable to non-pool tmux sessions concurrently (positive integer; unset = no cap)
  claudeArgs                                   Claude Code flags every mission starts with, ahead of its own (comma-separated, e.g., "--model,opus,--chrome"); a default model goes here
  claudeBinary                               Absolute path of the claude binary, for when the server cannot find claude on PATH (a leading ~/ is allowed; unset = search PATH, then known install locations)
  claudeCodeOAuthToken                       Claude Code OAuth token (stored in secure token file, not config.yml); prefer 'agenc token set/clear'
  paletteTmuxKeybinding                      Raw bind-key args for the command palette (default: "-n C-y")
  sessionTitleMaxWords                       Max words in auto-generated session titles (default: 15; range: 3-50)
  shellPathMode                              How the server asks your shell for PATH at start: "interactive" (default), "login" or "off"; read at server start: run 'agenc server stop' to apply
  terminalBackend                            Terminal multiplexer for mission windows: "tmux" or "rex" (default: "tmux"); read at server start: before switching, stop running missions with 'agenc mission stop' (a detached mission's window still lives in the old backend), then run 'agenc server stop'
  tmuxWindowTitle.busyBackgroundColor        Background color for window tab when Claude is working (default: "colour018", empty = disable)
  tmuxWindowTitle.busyForegroundColor        Foreground color for window tab when Claude is working (default: "", empty = disable)
  tmuxWindowTitle.attentionBackgroundColor   Background color for window tab when Claude needs attention (default: "colour136", empty = disable)
  tmuxWindowTitle.attentionForegroundColor   Foreground color for window tab when Claude needs attention (default: "", empty = disable)`,
	Args: cobra.ExactArgs(1),
	RunE: runConfigGet,
}

func init() {
	configCmd.AddCommand(configGetCmd)
}

func runConfigGet(cmd *cobra.Command, args []string) error {
	agencDirpath, err := ensureConfigured()
	if err != nil {
		return err
	}

	cfg, _, err := config.ReadAgencConfig(agencDirpath)
	if err != nil {
		return stacktrace.Propagate(err, "failed to read config")
	}

	key := args[0]
	value, err := getConfigValue(agencDirpath, cfg, key)
	if err != nil {
		return err
	}

	fmt.Println(value)
	return nil
}

// getConfigValue returns the string representation of a config key's current
// value, or "unset" if the key has not been explicitly set.
func getConfigValue(agencDirpath string, cfg *config.AgencConfig, key string) (string, error) {
	if v, ok := plainStringConfigValue(cfg, key); ok {
		if v == "" {
			return "unset", nil
		}
		return v, nil
	}
	switch key {
	case "attachedMissionLimit":
		if cfg.AttachedMissionLimit == nil {
			return "unset", nil
		}
		return strconv.Itoa(*cfg.AttachedMissionLimit), nil
	case "claudeArgs":
		if len(cfg.ClaudeArgs) == 0 {
			return "unset", nil
		}
		return strings.Join(cfg.ClaudeArgs, ","), nil
	case "claudeCodeOAuthToken":
		token, err := config.ReadOAuthToken(agencDirpath)
		if err != nil {
			return "", stacktrace.Propagate(err, "failed to read OAuth token")
		}
		if token == "" {
			return "unset", nil
		}
		return token, nil
	case "sessionTitleMaxWords":
		return strconv.Itoa(cfg.GetSessionTitleMaxWords()), nil
	case "tmuxWindowTitle.busyBackgroundColor":
		return formatOptionalColor(getTmuxWindowTitleField(cfg, key)), nil
	case "tmuxWindowTitle.busyForegroundColor":
		return formatOptionalColor(getTmuxWindowTitleField(cfg, key)), nil
	case "tmuxWindowTitle.attentionBackgroundColor":
		return formatOptionalColor(getTmuxWindowTitleField(cfg, key)), nil
	case "tmuxWindowTitle.attentionForegroundColor":
		return formatOptionalColor(getTmuxWindowTitleField(cfg, key)), nil
	default:
		return "", stacktrace.NewError(
			"unknown config key '%s'; supported keys: %s",
			key, formatSupportedKeys(),
		)
	}
}

// getTmuxWindowTitleField returns the raw *string pointer for a tmuxWindowTitle sub-key.
func getTmuxWindowTitleField(cfg *config.AgencConfig, key string) *string {
	t := cfg.TmuxWindowTitle
	if t == nil {
		return nil
	}
	switch key {
	case "tmuxWindowTitle.busyBackgroundColor":
		return t.BusyBackgroundColor
	case "tmuxWindowTitle.busyForegroundColor":
		return t.BusyForegroundColor
	case "tmuxWindowTitle.attentionBackgroundColor":
		return t.AttentionBackgroundColor
	case "tmuxWindowTitle.attentionForegroundColor":
		return t.AttentionForegroundColor
	default:
		return nil
	}
}

// formatOptionalColor formats a *string color value for display:
// nil → "unset", empty → "disabled", otherwise the value itself.
func formatOptionalColor(v *string) string {
	if v == nil {
		return "unset"
	}
	if *v == "" {
		return "disabled"
	}
	return *v
}

// formatSupportedKeys returns a comma-separated list of supported config keys.
func formatSupportedKeys() string {
	result := ""
	for i, key := range supportedConfigKeys {
		if i > 0 {
			result += ", "
		}
		result += key
	}
	return result
}

// plainStringConfigValue returns the value of a key stored as a plain string,
// and false for any other key. Empty means unset.
func plainStringConfigValue(cfg *config.AgencConfig, key string) (string, bool) {
	switch key {
	case "claudeBinary":
		return cfg.ClaudeBinary, true
	case "paletteTmuxKeybinding":
		return cfg.PaletteTmuxKeybinding, true
	case "shellPathMode":
		return cfg.ShellPathMode, true
	case "terminalBackend":
		return cfg.TerminalBackend, true
	}
	return "", false
}
