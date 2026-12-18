package cmd

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/mattn/go-isatty"
	"github.com/mieubrisse/stacktrace"
	"github.com/spf13/cobra"

	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/mission"
	"github.com/odyssey/agenc/internal/repo"
)

const gitOperationTimeout = 30 * time.Second

var configInitCmd = &cobra.Command{
	Use:   initCmdStr,
	Short: "Initialize agenc configuration (interactive)",
	Long: `Initialize agenc configuration through an interactive wizard.

If your config directory isn't backed by a git repo, prompts you to clone an
existing agenc-config repo or create a new one. The command is idempotent: if
already configured, it simply prints the current state.
`,
	RunE: runConfigInit,
}

func init() {
	configCmd.AddCommand(configInitCmd)
}

func runConfigInit(cmd *cobra.Command, args []string) error {
	dirpath, err := ensureConfigured()
	if err != nil {
		return err
	}

	// Always print summary (the only difference from auto-onboarding)
	configIsGitRepo := isGitRepo(config.GetConfigDirpath(dirpath))
	if !configIsGitRepo && shouldSkipSetup(os.Getenv) {
		fmt.Printf("Setup skipped because %s=1 is set; no config repo is connected.\n", config.SkipSetupEnvVar)
	}
	fmt.Println()
	printConfigSummary(dirpath, configIsGitRepo)
	return nil
}

// ensureConfigured is the single idempotent function that gets agenc into a
// working state. It resolves the agenc directory, ensures the directory
// structure, and verifies all required config is present.
//
// If config is incomplete:
//   - AGENC_SKIP_SETUP=1: returns the directory without prompting
//   - TTY available: runs the interactive setup wizard
//   - No TTY: returns an error
//
// If config is already complete: returns immediately.
func ensureConfigured() (string, error) {
	dirpath, err := config.GetAgencDirpath()
	if err != nil {
		return "", stacktrace.Propagate(err, "failed to get agenc directory path")
	}

	if err := handleFirstRun(dirpath); err != nil {
		return "", stacktrace.Propagate(err, "first-run setup failed")
	}

	if err := config.EnsureDirStructure(dirpath); err != nil {
		return "", stacktrace.Propagate(err, "failed to ensure directory structure")
	}

	// Check config completeness
	configDirpath := config.GetConfigDirpath(dirpath)
	configIsGitRepo := isGitRepo(configDirpath)

	if configIsGitRepo {
		return dirpath, nil // Already configured
	}

	// Scripts and agents set up a fresh directory with no TTY and no config
	// repo to offer; they opt out of the wizard and its auth check explicitly.
	// Commands read and write config.yml, so the directory and its seed file
	// must exist, but it deliberately stays a plain directory rather than a git
	// repo, so a later interactive 'config init' can still offer a real one.
	if shouldSkipSetup(os.Getenv) {
		if err := os.MkdirAll(configDirpath, 0755); err != nil {
			return "", stacktrace.Propagate(err, "failed to create config directory")
		}
		if err := config.EnsureConfigFile(dirpath); err != nil {
			return "", stacktrace.Propagate(err, "failed to seed config file")
		}
		return dirpath, nil
	}

	// Config incomplete — need TTY for interactive setup
	if !isatty.IsTerminal(os.Stdin.Fd()) {
		return "", stacktrace.NewError(
			"configuration is incomplete; run '%s %s %s' interactively, or set %s=1 to continue without a config repo",
			agencCmdStr, configCmdStr, initCmdStr, config.SkipSetupEnvVar,
		)
	}

	reader := bufio.NewReader(os.Stdin)

	_, err = setupConfigRepo(reader, configDirpath)
	if err != nil {
		return "", stacktrace.Propagate(err, "config repo setup failed")
	}
	// Check authentication. Under State Y, native Claude auth (claude auth login)
	// is the default — EnsureClaudeAuth only validates a pre-configured token if
	// one exists, and otherwise allows the spawn so Claude can surface its own
	// auth error. To store a long-lived token, run: agenc token set <token>
	if err := config.EnsureClaudeAuth(dirpath); err != nil {
		fmt.Println()
		fmt.Println("Authentication check failed:", err)
		fmt.Println()
		fmt.Println("To authenticate:")
		fmt.Println("  claude auth login            (native Claude authentication)")
		fmt.Println("  agenc token set <token>      (store a long-lived OAuth token)")
		fmt.Println("  agenc token setup            (interactive token wizard)")
		return "", stacktrace.Propagate(err, "authentication check failed")
	}

	return dirpath, nil
}

// shouldSkipSetup reports whether the caller opted out of first-run setup.
// Only the exact value "1" counts; anything else behaves as unset.
func shouldSkipSetup(getenv func(string) string) bool {
	return getenv(config.SkipSetupEnvVar) == "1"
}

// isGitRepo returns true if the directory contains a .git directory or file.
func isGitRepo(dirpath string) bool {
	_, err := os.Stat(filepath.Join(dirpath, ".git"))
	return err == nil
}

// setupConfigRepo prompts the user to clone an agenc-config repo into the
// config directory. If the user doesn't have an existing repo, offers to
// create one. Returns true if a repo was cloned.
func setupConfigRepo(reader *bufio.Reader, configDirpath string) (bool, error) {
	fmt.Println("Your config directory is not backed by a git repo.")

	hasRepo, err := promptYesNo(reader, "Do you have an existing agenc config repo to clone? [y/N] ")
	if err != nil {
		return false, err
	}

	if hasRepo {
		return promptAndCloneConfigRepo(reader, configDirpath)
	}

	// No existing repo — offer to create one
	return offerCreateConfigRepo(reader, configDirpath)
}

// promptAndCloneConfigRepo asks the user for a repo reference and clones it
// into the config directory.
func promptAndCloneConfigRepo(reader *bufio.Reader, configDirpath string) (bool, error) {
	fmt.Println()
	printRepoFormatHelp()
	fmt.Print("\nRepo: ")

	repoRef, err := reader.ReadString('\n')
	if err != nil {
		return false, stacktrace.Propagate(err, "failed to read input")
	}
	repoRef = strings.TrimSpace(repoRef)

	if repoRef == "" {
		fmt.Println("No repo provided, skipping.")
		return false, nil
	}

	if err := cloneIntoConfigDir(configDirpath, repoRef); err != nil {
		return false, err
	}

	return true, nil
}

// offerCreateConfigRepo asks the user if they'd like to create a new config
// repo on GitHub. If yes, creates it as a private repo and clones it into the
// config directory.
func offerCreateConfigRepo(reader *bufio.Reader, configDirpath string) (bool, error) {
	wantsCreate, err := promptYesNo(reader, "Would you like to create one? [y/N] ")
	if err != nil {
		return false, err
	}

	if !wantsCreate {
		fmt.Println("Skipping config repo setup.")
		return false, nil
	}

	fmt.Print("Repo name (owner/repo): ")
	repoRef, err := reader.ReadString('\n')
	if err != nil {
		return false, stacktrace.Propagate(err, "failed to read input")
	}
	repoRef = strings.TrimSpace(repoRef)

	if repoRef == "" {
		fmt.Println("No repo name provided, skipping.")
		return false, nil
	}

	if err := createAndCloneConfigRepo(configDirpath, repoRef); err != nil {
		return false, err
	}

	return true, nil
}

// createAndCloneConfigRepo creates a new private GitHub repo using the gh CLI,
// then clones it into the config directory.
func createAndCloneConfigRepo(configDirpath string, repoRef string) error {
	agencDirpath, err := config.GetAgencDirpath()
	if err != nil {
		return stacktrace.Propagate(err, "failed to get agenc directory path")
	}

	// Validate the repo reference parses correctly
	defaultOwner := repo.GetDefaultGitHubUser()
	preferSSH, _, _ := repo.GetProtocolPreference(agencDirpath)
	_, _, err = mission.ParseRepoReference(repoRef, preferSSH, defaultOwner)
	if err != nil {
		return stacktrace.Propagate(err, "invalid repo name")
	}

	// Create the repo as private via gh CLI
	fmt.Printf("Creating private repo %s...\n", repoRef)
	ghCmd := exec.Command("gh", "repo", "create", repoRef, "--private")
	ghCmd.Stdout = os.Stdout
	ghCmd.Stderr = os.Stderr
	if err := ghCmd.Run(); err != nil {
		return stacktrace.Propagate(err, "failed to create GitHub repo (is the 'gh' CLI installed and authenticated?)")
	}

	fmt.Println("Repo created.")

	// Clone the newly created repo into the config directory
	if err := cloneIntoConfigDir(configDirpath, repoRef); err != nil {
		return err
	}

	return nil
}

// cloneIntoConfigDir clones the given repo reference into the config directory,
// backing up any existing seed files first and re-seeding missing files after.
func cloneIntoConfigDir(configDirpath string, repoRef string) error {
	agencDirpath, err := config.GetAgencDirpath()
	if err != nil {
		return stacktrace.Propagate(err, "failed to get agenc directory path")
	}

	// Determine protocol preference from gh config or existing repos.
	// Falls back to HTTPS when no preference can be determined.
	preferSSH, _, _ := repo.GetProtocolPreference(agencDirpath)

	defaultOwner := repo.GetDefaultGitHubUser()
	_, cloneURL, err := mission.ParseRepoReference(repoRef, preferSSH, defaultOwner)
	if err != nil {
		return stacktrace.Propagate(err, "invalid repo reference")
	}

	// Back up the existing config directory if it exists, so we can restore
	// on clone failure.
	backupDirpath := configDirpath + ".bak"
	hadExistingDir := false
	if _, statErr := os.Stat(configDirpath); statErr == nil {
		hadExistingDir = true
		if err := os.Rename(configDirpath, backupDirpath); err != nil {
			return stacktrace.Propagate(err, "failed to back up config directory")
		}
	}

	fmt.Printf("Cloning %s into config directory...\n", cloneURL)

	ctx, cancel := context.WithTimeout(context.Background(), gitOperationTimeout)
	defer cancel()

	// "--" ends git's options, so a cloneURL beginning with "-" is never one.
	gitCmd := exec.CommandContext(ctx, "git", "clone", "--", cloneURL, configDirpath)
	gitCmd.Stdout = os.Stdout
	gitCmd.Stderr = os.Stderr
	if err := gitCmd.Run(); err != nil {
		if hadExistingDir {
			// Restore the pre-existing config directory
			if restoreErr := os.Rename(backupDirpath, configDirpath); restoreErr != nil {
				fmt.Fprintf(os.Stderr, "Warning: failed to restore config backup: %v\n", restoreErr)
			}
		} else {
			// Remove any partial clone artifacts so we don't leave a
			// non-git config directory behind
			_ = os.RemoveAll(configDirpath)
		}
		return stacktrace.Propagate(err, "failed to clone config repo")
	}

	// Remove backup if we made one
	if hadExistingDir {
		_ = os.RemoveAll(backupDirpath)
	}

	// Re-seed any files the clone might not have (config.yml)
	if err := config.EnsureConfigFile(agencDirpath); err != nil {
		return stacktrace.Propagate(err, "failed to seed config file after clone")
	}

	fmt.Println("Config repo cloned successfully.")
	return nil
}

// promptYesNo prints the given prompt and reads a y/n answer from the reader.
// It returns true for "y"/"yes", false for "n"/"no"/empty. For any other
// input it prints a warning and re-prompts.
func promptYesNo(reader *bufio.Reader, prompt string) (bool, error) {
	for {
		fmt.Print(prompt)
		answer, err := reader.ReadString('\n')
		if err != nil {
			return false, stacktrace.Propagate(err, "failed to read input")
		}
		answer = strings.TrimSpace(strings.ToLower(answer))

		switch answer {
		case "y", "yes":
			return true, nil
		case "n", "no", "":
			return false, nil
		default:
			fmt.Println("Please enter y or n.")
		}
	}
}

// printRepoFormatHelp prints the accepted repo reference formats. Use this
// anywhere we prompt the user for a repo reference so the guidance is
// consistent.
func printRepoFormatHelp() {
	fmt.Println("Accepted formats:")

	// Check if default GitHub user is available (from gh CLI)
	if defaultUser := repo.GetDefaultGitHubUser(); defaultUser != "" {
		fmt.Printf("  repo                               shorthand (expands to %s/repo via your `gh auth login`)\n", defaultUser)
	}

	fmt.Println("  owner/repo                         shorthand")
	fmt.Println("  github.com/owner/repo              canonical name")
	fmt.Println("  https://github.com/owner/repo      HTTPS URL")
	fmt.Println("  git@github.com:owner/repo.git      SSH URL")

	// Hint about logging into gh if no default user
	if repo.GetDefaultGitHubUser() == "" {
		fmt.Println()
		fmt.Println("Tip: Single-word shorthand works automatically if you're logged into gh:")
		fmt.Println("  gh auth login")
	}
}

// printConfigSummary prints the current configuration state.
func printConfigSummary(agencDirpath string, configIsGitRepo bool) {
	fmt.Println("Configuration summary:")

	if configIsGitRepo {
		fmt.Println("  Config repo: set up")
	} else {
		fmt.Println("  Config repo: not configured")
	}

	token, err := config.ReadOAuthToken(agencDirpath)
	if err == nil && token != "" {
		fmt.Println("  OAuth token: configured")
	} else {
		fmt.Println("  OAuth token: not set")
	}
}
