package cmd

import (
	"fmt"

	"github.com/mieubrisse/stacktrace"
	"github.com/spf13/cobra"

	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/rex"
	"github.com/odyssey/agenc/internal/tmux"
)

var configPaletteCommandUpdateCmd = &cobra.Command{
	Use:   updateCmdStr + " <name>",
	Short: "Update a palette command",
	Long: `Update a palette command in config.yml.

Works for both built-in and custom commands. For built-ins, creates or updates
the config override entry. At least one flag must be provided.

The keybinding value is passed through to tmux's bind-key command. By default,
keybindings live in the AgenC key table (prefix + a, <key>). To make a global
binding that works anywhere without the AgenC leader, prefix with "-n":

  --keybinding="f"       → prefix + a, f  (AgenC table)
  --keybinding="-n C-s"  → Ctrl-s globally (root table, no prefix needed)

Use --disabled to hide a command from the palette without removing its config.
Use --disabled=false to re-enable a previously disabled command.

Example:
  agenc config paletteCommand update showNotifications --keybinding="C-j"
  agenc config paletteCommand update stopMission --keybinding="-n C-s"
  agenc config paletteCommand update nukeMissions --disabled
`,
	Args: cobra.ExactArgs(1),
	RunE: runConfigPaletteCommandUpdate,
}

func init() {
	configPaletteCommandCmd.AddCommand(configPaletteCommandUpdateCmd)
	configPaletteCommandUpdateCmd.Flags().String(paletteCommandTitleFlagName, "", "title shown in the palette picker")
	configPaletteCommandUpdateCmd.Flags().String(paletteCommandCommandFlagName, "", "full command to execute")
	configPaletteCommandUpdateCmd.Flags().String(paletteCommandKeybindingFlagName, "", "tmux keybinding (e.g. \"f\", \"C-y\", or \"-n C-s\" for global)")
	configPaletteCommandUpdateCmd.Flags().String(paletteCommandDescriptionFlagName, "", "description shown alongside the title")
	configPaletteCommandUpdateCmd.Flags().Bool(paletteCommandDisabledFlagName, false, "hide this command from the palette")
}

func runConfigPaletteCommandUpdate(cmd *cobra.Command, args []string) error {
	name := args[0]

	allFlags := []string{
		paletteCommandTitleFlagName, paletteCommandCommandFlagName,
		paletteCommandKeybindingFlagName, paletteCommandDescriptionFlagName,
		paletteCommandDisabledFlagName,
	}
	if !anyFlagChanged(cmd, allFlags) {
		return stacktrace.NewError("at least one of --%s, --%s, --%s, --%s, or --%s must be provided",
			paletteCommandTitleFlagName, paletteCommandCommandFlagName,
			paletteCommandKeybindingFlagName, paletteCommandDescriptionFlagName,
			paletteCommandDisabledFlagName)
	}

	cfg, cm, release, err := readConfigWithComments()
	if err != nil {
		return err
	}
	defer release()
	agencDirpath, err := config.GetAgencDirpath()
	if err != nil {
		return stacktrace.Propagate(err, "failed to get agenc directory path")
	}

	isBuiltin := config.IsBuiltinPaletteCommand(name)
	existing, existsInConfig := cfg.PaletteCommands[name]

	// For non-builtins, must already exist in config
	if !isBuiltin && !existsInConfig {
		return stacktrace.NewError("palette command '%s' not found; use '%s %s %s %s' to add it",
			name, agencCmdStr, configCmdStr, paletteCommandCmdStr, addCmdStr)
	}

	// Apply string flags that map to *string fields
	stringPtrFields := []struct {
		flagName string
		target   **string
	}{
		{paletteCommandTitleFlagName, &existing.Title},
		{paletteCommandCommandFlagName, &existing.Command},
		{paletteCommandKeybindingFlagName, &existing.TmuxKeybinding},
		{paletteCommandDescriptionFlagName, &existing.Description},
	}
	for _, f := range stringPtrFields {
		if err := applyStringFlag(cmd, f.flagName, func(value string) error {
			*f.target = config.StringPtr(value)
			return nil
		}); err != nil {
			return stacktrace.Propagate(err, "failed to apply palette command string flag")
		}
	}

	if err := applyBoolFlag(cmd, paletteCommandDisabledFlagName, func(disabled bool) error {
		existing.Disabled = disabled
		return nil
	}); err != nil {
		return stacktrace.Propagate(err, "failed to apply palette command disabled flag")
	}

	if cfg.PaletteCommands == nil {
		cfg.PaletteCommands = make(map[string]config.PaletteCommandConfig)
	}

	// Clean up empty builtin overrides — if no fields differ from the
	// builtin defaults, remove the entry entirely instead of leaving a
	// stale {} in config.yml.
	if isBuiltin && existing.IsEmpty() {
		delete(cfg.PaletteCommands, name)
	} else {
		cfg.PaletteCommands[name] = existing
	}

	// Validate uniqueness before writing
	configFilepath := config.GetConfigFilepath(agencDirpath)
	resolved := cfg.GetResolvedPaletteCommands()
	if err := validateResolvedUniqueness(resolved, configFilepath); err != nil {
		return err
	}

	if err := config.WriteAgencConfig(agencDirpath, cfg, cm); err != nil {
		return stacktrace.Propagate(err, "failed to write config")
	}

	if isBuiltin {
		fmt.Printf("Updated builtin palette command '%s'\n", name)
	} else {
		fmt.Printf("Updated palette command '%s'\n", name)
	}

	if err := tmux.RefreshKeybindings(agencDirpath); err != nil {
		fmt.Printf("Warning: failed to reload tmux keybindings: %v\n", err)
	}
	if err := rex.RefreshIfInstalled(agencDirpath); err != nil {
		fmt.Printf("Warning: failed to reload Rex keybindings: %v\n", err)
	}

	return nil
}
