package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mieubrisse/stacktrace"
	"github.com/spf13/cobra"

	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/mission"
	"github.com/odyssey/agenc/internal/repo"
	"github.com/odyssey/agenc/internal/server"
)

var cloneFlag string
var promptFlag string
var blankFlag bool
var adjutantFlag bool
var noFocusFlag bool
var headlessFlag bool
var sourceFlag string
var sourceIDFlag string
var sourceMetadataFlag string

// missionClaudePassthroughArgs holds the argv the user wrote after the `--`
// separator, to be handed to the mission's Claude process verbatim. It is the
// only way a mission gets Claude flags of its own, model and effort included.
// Resolved once in runMissionNew, before the positional args are interpreted as
// a repo reference, and read from there by every create path. Package-level because
// the create paths are reached through the fzf picker and take no args, which
// is how every other `mission new` flag is already carried.
var missionClaudePassthroughArgs []string

// missionEnvAssignmentFlagValues holds the raw NAME=VALUE assignments the user
// wrote on --env, one entry per occurrence of the flag.
var missionEnvAssignmentFlagValues []string

// missionEnv is missionEnvAssignmentFlagValues parsed into the map stored on
// the mission. Resolved once in runMissionNew so a malformed assignment is a
// parse error before any mission exists, and read from there by every create
// path, which is how every other `mission new` flag is already carried.
var missionEnv map[string]string

var missionNewCmd = &cobra.Command{
	Use: newCmdStr + " [repo] [flags] [-- claude-args...]",
	// Cobra otherwise appends its own "[flags]" after the whole Use string,
	// which would read as though AgenC flags go after the "--" separator. They
	// do not: anything after it is Claude's.
	DisableFlagsInUseLine: true,
	Short:                 "Create a new mission and launch claude",
	Long: fmt.Sprintf(`Create a new mission and launch claude.

Without arguments, opens an interactive fzf picker showing your repo library.
With arguments, accepts a git reference (URL, shorthand like owner/repo, or
local path).

Use --%s <mission-uuid> to create a new mission with a full copy of an
existing mission's agent directory.

Anything after a "--" separator is handed to the mission's Claude process
verbatim. That is how a mission's model and effort are chosen, and how any
other Claude Code flag is reached; AgenC has no flags of its own for them:

  %s %s %s owner/repo -- --model opus --effort high
  %s %s %s owner/repo -- --append-system-prompt "Tonight is for reflection."

The args are stored on the mission, so they survive reload, restart and the
wrapper's own respawns, and they never touch a shell — a value containing
spaces, quotes or newlines arrives at Claude exactly as written. They apply to
that mission alone.

Claude resolves a repeated scalar flag last-wins, and these are appended after
the "claudeArgs" config chain, so a flag given here outranks the same flag from
config — which is how a mission overrides a default model set there.

A clone inherits the source mission's Claude args when nothing follows "--".
Anything after "--" replaces that list entirely rather than adding to it, so
"--%s X -- --model sonnet" runs with only "--model sonnet". Creation says which
of the two happened.

Two Claude flags will disable part of AgenC if passed this way, and creation
warns when it sees them: "--settings" replaces AgenC's own operational overlay
rather than adding to it, and "--bare" skips hooks altogether. Either one stops
the mission reporting its state back to AgenC.

Use --%s to put an environment variable in the mission's Claude process,
repeating the flag for each one:

  %s %s %s owner/repo --%s REFLECTION_SESSION=1

This is how a session gets marked for a Claude Code hook to recognise. It is a
separate channel from the passthrough above precisely so that marking a session
does not need "--settings", which would replace AgenC's operational overlay
rather than adding to it. Like the passthrough args, these are stored on the
mission and survive reload and restart, and they apply to that mission alone --
a clone does not inherit them, so a marker cannot spread to missions nobody
declared.

The names AgenC owns are refused rather than silently dropped, so
"--%s AGENC_MISSION_SOURCE=cron" is an error at creation instead of a mission
that quietly does not get what it asked for. AgenC also drops those names from
the mission's variables at every spawn, so whatever reaches the mission record
never takes effect: the variable carries AgenC's own value, or nothing.`,
		cloneFlagName,
		agencCmdStr, missionCmdStr, newCmdStr,
		agencCmdStr, missionCmdStr, newCmdStr,
		cloneFlagName,
		envFlagName,
		agencCmdStr, missionCmdStr, newCmdStr, envFlagName,
		envFlagName),
	Args: cobra.ArbitraryArgs,
	RunE: runMissionNew,
}

func init() {
	missionNewCmd.Flags().StringVar(&cloneFlag, cloneFlagName, "", "mission UUID to clone agent directory from")
	missionNewCmd.Flags().StringVar(&promptFlag, promptFlagName, "", "initial prompt to start Claude with")
	missionNewCmd.Flags().BoolVar(&blankFlag, blankFlagName, false, "create a blank mission with no repo (skip picker)")
	missionNewCmd.Flags().BoolVar(&adjutantFlag, adjutantFlagName, false, "create an Adjutant mission")
	missionNewCmd.Flags().BoolVar(&noFocusFlag, noFocusFlagName, false, "don't focus the new mission's tmux window after creation")
	missionNewCmd.Flags().BoolVar(&headlessFlag, headlessFlagName, false, "run in headless mode (no terminal, outputs to log)")
	// StringArrayVar rather than StringSliceVar: the slice variant splits each
	// value on commas, which would silently cut a value that legitimately
	// contains one (a list, a JSON fragment, a sentence).
	missionNewCmd.Flags().StringArrayVar(&missionEnvAssignmentFlagValues, envFlagName, nil, "environment variable to set in the mission's Claude process, as NAME=VALUE (repeatable)")
	missionNewCmd.Flags().StringVar(&sourceFlag, "source", "", "mission source type (internal use)")
	missionNewCmd.Flags().StringVar(&sourceIDFlag, "source-id", "", "mission source identifier (internal use)")
	missionNewCmd.Flags().StringVar(&sourceMetadataFlag, "source-metadata", "", "mission source metadata JSON (internal use)")
	missionNewCmd.Flags().MarkHidden("source")
	missionNewCmd.Flags().MarkHidden("source-id")
	missionNewCmd.Flags().MarkHidden("source-metadata")
	missionCmd.AddCommand(missionNewCmd)
}

// splitAtClaudePassthroughSeparator divides the positional args a caller gave
// `mission new` into the ones AgenC reads as a repo reference and the ones it
// passes to Claude verbatim. dashIndex is Cobra's ArgsLenAtDash: the number of
// args that preceded a "--" separator, or -1 when the caller wrote none.
//
// A trailing "--" with nothing after it yields no passthrough args rather than
// an empty-but-present list, so "the caller passed none" has one representation
// whether or not they typed a separator.
func splitAtClaudePassthroughSeparator(args []string, dashIndex int) ([]string, []string) {
	if dashIndex < 0 {
		return args, nil
	}
	if dashIndex >= len(args) {
		return args, nil
	}
	return args[:dashIndex], args[dashIndex:]
}

// printClaudePassthroughArgsWarnings says out loud when the passthrough args
// contain a Claude flag that switches off part of AgenC. It warns rather than
// refuses: the caller can run `claude` with the same flag directly, so refusing
// would withhold nothing, and screening the list would defeat a channel whose
// point is that a new Claude flag needs no AgenC change. What it prevents is
// the consequence being silent — a mission that runs on while the hooks AgenC
// tracks its state with are gone looks healthy and reports nothing.
func printClaudePassthroughArgsWarnings() {
	for _, warning := range mission.ClaudePassthroughArgsWarnings(missionClaudePassthroughArgs) {
		fmt.Fprintf(os.Stderr, "Warning: %s\n", warning)
	}
}

// repoLibraryEntry represents a single repo discovered in the
// $AGENC_DIRPATH/repos/ directory tree.
type repoLibraryEntry struct {
	RepoName string
}

func runMissionNew(cmd *cobra.Command, args []string) error {
	if _, err := ensureConfigured(); err != nil {
		return err
	}
	ensureServerRunning()

	// Split the positional args at the "--" separator before anything tries to
	// read them as a repo reference. Cobra hands everything after the separator
	// through as positional args without parsing it, which is what lets a
	// Claude flag AgenC knows nothing about reach the mission untouched.
	args, missionClaudePassthroughArgs = splitAtClaudePassthroughSeparator(args, cmd.ArgsLenAtDash())
	printClaudePassthroughArgsWarnings()

	// Parse the environment assignments before anything is created, so a
	// malformed one costs the caller an error message rather than a mission
	// that exists and cannot carry what they asked for.
	parsedMissionEnv, err := mission.ParseMissionEnvAssignments(missionEnvAssignmentFlagValues)
	if err != nil {
		return stacktrace.Propagate(err, "failed to read the --%s flags", envFlagName)
	}
	missionEnv = parsedMissionEnv

	// Provenance auto-population: when invoked from inside a mission and the
	// caller didn't explicitly set --source, stamp source="mission" and
	// source_id=$AGENC_MISSION_UUID. The calling agent cannot forget to
	// record provenance — the CLI does it. Explicit --source always wins
	// (e.g., a cron firing from a mission context with --source=cron).
	if sourceFlag == "" {
		if parentUUID := os.Getenv(config.MissionUUIDEnvVar); parentUUID != "" {
			sourceFlag = "mission"
			sourceIDFlag = parentUUID
		}
	}

	// Cheap validation: source and source-id must travel together.
	if (sourceFlag == "") != (sourceIDFlag == "") {
		return stacktrace.NewError("--source and --source-id must be set together")
	}
	if len(sourceIDFlag) > 256 {
		return stacktrace.NewError("--source-id exceeds 256 characters")
	}

	if cloneFlag != "" {
		return runMissionNewWithClone()
	}

	if adjutantFlag {
		return createAndLaunchAdjutantMission(promptFlag)
	}

	if blankFlag {
		return createAndLaunchMission("", promptFlag)
	}

	return runMissionNewWithPicker(args)
}

// runMissionNewWithClone creates a new mission by cloning the agent directory
// of an existing mission. The source mission's git_repo carries over to the
// new mission.
func runMissionNewWithClone() error {
	client, err := serverClient()
	if err != nil {
		return err
	}

	sourceMission, err := client.GetMission(cloneFlag)
	if err != nil {
		return stacktrace.Propagate(err, "failed to get source mission")
	}

	tmuxSession, callingPane := "", ""
	if !headlessFlag {
		tmuxSession, callingPane = getCallerTarget()
	}

	fmt.Println("Preparing mission...")
	missionRecord, err := client.CreateMissionResponse(server.CreateMissionRequest{
		Repo:        sourceMission.GitRepo,
		Prompt:      promptFlag,
		CloneFrom:   sourceMission.ID,
		TmuxSession: tmuxSession,
		CallingPane: callingPane,
		Headless:    headlessFlag,
		NoFocus:     noFocusFlag,

		ClaudePassthroughArgs: missionClaudePassthroughArgs,
		ClaudeEnv:             missionEnv,
	})
	if err != nil {
		return stacktrace.Propagate(err, "failed to create mission")
	}

	fmt.Printf("Created mission: %s (cloned from %s)\n", missionRecord.ShortID, sourceMission.ShortID)
	printClonedClaudeArgsOutcome(sourceMission.ClaudePassthroughArgs, missionRecord.ClaudePassthroughArgs)
	if agencDirpath, err := config.GetAgencDirpath(); err == nil {
		fmt.Printf("Mission directory: %s\n", config.GetMissionDirpath(agencDirpath, missionRecord.ID))
	}

	printLaunchDestination(missionRecord, tmuxSession, callingPane)

	return nil
}

// printClonedClaudeArgsOutcome says what a clone did with the source mission's
// Claude args. Echoing back flags the caller just typed would be noise, so the
// two cases worth naming are the ones the caller did not type: the source's list
// carried over (a stronger, more expensive model is a surprise to discover
// later), or the caller's list replaced it (the source's system prompt, add-dirs
// and the rest were dropped, by design, and must not be dropped silently).
func printClonedClaudeArgsOutcome(sourceClaudeArgs []string, clonedClaudeArgs []string) {
	if len(sourceClaudeArgs) == 0 {
		return
	}
	if len(missionClaudePassthroughArgs) == 0 {
		fmt.Printf("Inherited Claude args: %s\n", mission.FormatClaudePassthroughArgs(clonedClaudeArgs))
		return
	}
	fmt.Printf("Replaced the source mission's Claude args: %s\n", mission.FormatClaudePassthroughArgs(sourceClaudeArgs))
	fmt.Printf("Claude args: %s\n", mission.FormatClaudePassthroughArgs(clonedClaudeArgs))
}

// runMissionNewWithPicker shows an fzf picker over the repo library, or resolves
// a positional arg as a repo reference.
func runMissionNewWithPicker(args []string) error {
	agencDirpath, err := config.GetAgencDirpath()
	if err != nil {
		return stacktrace.Propagate(err, "failed to get agenc directory path")
	}

	entries := listRepoLibrary(agencDirpath)

	input := strings.Join(args, " ")

	// No args: show fzf picker with sentinel (Blank Mission option)
	if input == "" {
		picked, err := selectFromRepoLibrary(agencDirpath, entries, "")
		if err != nil {
			return err
		}
		if picked == nil {
			return nil // user cancelled fzf
		}
		return launchFromLibrarySelection(picked)
	}

	// Try to resolve as a git reference (URL, path, shorthand)
	if repo.LooksLikeRepoReference(input) {
		result, err := ResolveRepoInput(input, "Select repo: ")
		if err != nil {
			return err
		}
		return launchFromLibrarySelection(&repoLibraryEntry{RepoName: result.RepoName})
	}

	// Non-empty input that doesn't look like a repo reference is an error
	return stacktrace.NewError("not a valid repo reference: %s", input)
}

// adjutantSentinelRepoName is the sentinel value used in fzf picker entries
// to represent the "Adjutant" option.
const adjutantSentinelRepoName = ".adjutant-sentinel"

// cloneNewRepoSentinelRepoName is the sentinel value used in fzf picker entries
// to represent the "Github Repo" option.
const cloneNewRepoSentinelRepoName = "__clone_new__"

// launchFromLibrarySelection creates and launches a mission based on the
// library picker selection.
func launchFromLibrarySelection(selection *repoLibraryEntry) error {
	if selection.RepoName == adjutantSentinelRepoName {
		return createAndLaunchAdjutantMission(promptFlag)
	}

	if selection.RepoName == cloneNewRepoSentinelRepoName {
		result, err := promptForRepoLocator()
		if err != nil {
			return err
		}
		if result == nil {
			return nil // user cancelled
		}
		return createAndLaunchMission(result.RepoName, promptFlag)
	}

	if selection.RepoName == "" {
		// NONE selected — Blank Mission
		return createAndLaunchMission("", promptFlag)
	}

	// Repo selected — clone into agent directory
	return createAndLaunchMission(selection.RepoName, promptFlag)
}

// createAndLaunchAdjutantMission creates an Adjutant mission via the server,
// which spawns a wrapper in a tmux pool window.
func createAndLaunchAdjutantMission(initialPrompt string) error {
	client, err := serverClient()
	if err != nil {
		return err
	}

	tmuxSession, callingPane := "", ""
	if !headlessFlag {
		tmuxSession, callingPane = getCallerTarget()
	}

	fmt.Println("Preparing mission...")
	missionRecord, err := client.CreateMissionResponse(server.CreateMissionRequest{
		Adjutant:    true,
		Prompt:      initialPrompt,
		TmuxSession: tmuxSession,
		CallingPane: callingPane,
		Headless:    headlessFlag,
		NoFocus:     noFocusFlag,

		ClaudePassthroughArgs: missionClaudePassthroughArgs,
		ClaudeEnv:             missionEnv,
	})
	if err != nil {
		return stacktrace.Propagate(err, "failed to create adjutant mission")
	}

	fmt.Printf("Created Adjutant mission: %s\n", missionRecord.ShortID)

	printLaunchDestination(missionRecord, tmuxSession, callingPane)

	return nil
}

// listRepoLibrary scans $AGENC_DIRPATH/repos/ three levels deep
// (github.com/owner/repo) and returns an entry for every repo found on disk.
// Results are sorted alphabetically.
func listRepoLibrary(agencDirpath string) []repoLibraryEntry {
	reposDirpath := config.GetReposDirpath(agencDirpath)

	var entries []repoLibraryEntry

	// Walk three levels: host/owner/repo
	hosts, _ := os.ReadDir(reposDirpath)
	for _, host := range hosts {
		if !host.IsDir() {
			continue
		}
		owners, _ := os.ReadDir(filepath.Join(reposDirpath, host.Name()))
		for _, owner := range owners {
			if !owner.IsDir() {
				continue
			}
			repos, _ := os.ReadDir(filepath.Join(reposDirpath, host.Name(), owner.Name()))
			for _, repo := range repos {
				if !repo.IsDir() || !config.IsLibraryRepoDirname(repo.Name()) {
					continue
				}
				repoName := host.Name() + "/" + owner.Name() + "/" + repo.Name()
				entries = append(entries, repoLibraryEntry{
					RepoName: repoName,
				})
			}
		}
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].RepoName < entries[j].RepoName
	})

	return entries
}

// withDefaultRepoIcon prefixes display with the default 📦 icon when repoName
// has no configured emoji, so every New Mission row carries an icon. It adds no
// color: display comes back colored only if it went in colored.
func withDefaultRepoIcon(display, repoName string, cfg *config.AgencConfig) string {
	if cfg == nil || cfg.GetRepoEmoji(repoName) == "" {
		return "📦  " + display
	}
	return display
}

// selectFromRepoLibrary presents an fzf picker over the repo library entries.
// An "Adjutant" option is prepended as the first data row, followed by
// repo entries. A NONE sentinel (Blank Mission) is appended at the bottom.
func selectFromRepoLibrary(agencDirpath string, entries []repoLibraryEntry, initialQuery string) (*repoLibraryEntry, error) {
	var rows [][]string
	rows = append(rows, []string{"🤖  Adjutant"})
	rows = append(rows, []string{"🐙  Github Repo"})
	cfg, _, _ := config.ReadAgencConfig(agencDirpath)
	for _, entry := range entries {
		display := withDefaultRepoIcon(formatRepoDisplayForPicker(entry.RepoName, false, cfg), entry.RepoName, cfg)
		rows = append(rows, []string{display})
	}

	sentinelRow := []string{"😶  Blank Mission"}

	indices, err := runFzfPickerWithSentinel(FzfPickerConfig{
		Prompt:       "Select repo: ",
		Headers:      []string{"REPO"},
		Rows:         rows,
		MultiSelect:  false,
		InitialQuery: initialQuery,
	}, sentinelRow)
	if err != nil {
		return nil, stacktrace.Propagate(err, "'fzf' binary not found in PATH; install fzf or pass a repo reference as an argument")
	}
	if indices == nil {
		return nil, nil
	}

	// Sentinel row returns index -1
	if len(indices) > 0 && indices[0] == -1 {
		return &repoLibraryEntry{}, nil
	}

	if len(indices) == 0 {
		return nil, stacktrace.NewError("no selection made")
	}

	idx := indices[0]
	if idx == 0 {
		// Adjutant row selected
		return &repoLibraryEntry{RepoName: adjutantSentinelRepoName}, nil
	}
	if idx == 1 {
		// Github Repo row selected
		return &repoLibraryEntry{RepoName: cloneNewRepoSentinelRepoName}, nil
	}

	// Adjust index for the two special rows (adjutant + clone new)
	return &entries[idx-2], nil
}

// createAndLaunchMission creates the mission record and directory via the
// server, which spawns a wrapper in a tmux pool window.
// gitRepoName is the canonical repo name stored in the DB (e.g.
// "github.com/owner/repo"); empty when no git repo is involved.
// initialPrompt is optional; if non-empty, it will be sent to Claude.
func createAndLaunchMission(
	gitRepoName string,
	initialPrompt string,
) error {
	client, err := serverClient()
	if err != nil {
		return err
	}

	tmuxSession, callingPane := "", ""
	if !headlessFlag {
		tmuxSession, callingPane = getCallerTarget()
	}

	fmt.Println("Preparing mission...")
	missionRecord, err := client.CreateMissionResponse(server.CreateMissionRequest{
		Repo:           gitRepoName,
		Prompt:         initialPrompt,
		TmuxSession:    tmuxSession,
		CallingPane:    callingPane,
		Headless:       headlessFlag,
		Source:         sourceFlag,
		SourceID:       sourceIDFlag,
		SourceMetadata: sourceMetadataFlag,
		NoFocus:        noFocusFlag,

		ClaudePassthroughArgs: missionClaudePassthroughArgs,
		ClaudeEnv:             missionEnv,
	})
	if err != nil {
		return stacktrace.Propagate(err, "failed to create mission")
	}

	fmt.Printf("Created mission: %s\n", missionRecord.ShortID)

	printLaunchDestination(missionRecord, tmuxSession, callingPane)

	return nil
}

// printLaunchDestination reports where the new mission ended up. callingPane
// is what getCallerTarget returned: non-empty only under Rex, where the server
// moves the new window into that pane's session.
func printLaunchDestination(missionRecord *server.MissionResponse, tmuxSession, callingPane string) {
	if missionRecord.NotShown {
		fmt.Printf("Not shown in any session. To open it: agenc mission attach %s\n", missionRecord.ShortID)
		return
	}
	fmt.Println(launchDestinationMessage(headlessFlag, sourceFlag, tmuxSession, callingPane, callerIsUnderRex()))
}

// callerIsUnderRex reports whether getCallerTarget would pick the Rex block,
// from the environment alone: Rex set REX_BLOCK and there is no tmux session
// to prefer. It never queries tmux, so the headless path stays as it was.
func callerIsUnderRex() bool {
	return os.Getenv(rexBlockEnvVar) != "" &&
		os.Getenv(config.CallingSessionNameEnvVar) == "" &&
		os.Getenv("TMUX") == ""
}

// launchDestinationMessage words printLaunchDestination's line as plain text.
// The headless check must come first: headless missions are never linked into
// a user session, whatever the source, so the source/session-based messages
// would misreport them (agenc-vupc). The tmux wording is unchanged; under Rex
// a calling pane means the window was shown in the caller's session, and the
// wording names no tmux-only concept.
func launchDestinationMessage(headless bool, source, tmuxSession, callingPane string, underRex bool) string {
	if headless {
		if underRex {
			return "Running headless (pool window; not linked to any session)"
		}
		return "Running headless (pool window; not linked to any tmux session)"
	}
	if tmuxSession == "" && callingPane != "" {
		return "Launched in a pool window, shown in your current session"
	}
	if tmuxSession != "" || source == "mission" {
		return "Launched in tmux pool"
	}
	return "Running in background (pool window)"
}

// promptForRepoLocator interactively prompts the user for a repo locator,
// printing the accepted formats and looping on invalid input. Returns nil, nil
// when the user cancels with ESC or Ctrl+C.
func promptForRepoLocator() (*repo.RepoResolutionResult, error) {
	agencDirpath, err := config.GetAgencDirpath()
	if err != nil {
		return nil, stacktrace.Propagate(err, "failed to get agenc directory path")
	}

	fmt.Println()
	printRepoFormatHelp()

	for {
		input, err := readRawLine("\nRepo (ESC to cancel): ")
		if err != nil {
			if errors.Is(err, errPromptCancelled) {
				return nil, nil
			}
			return nil, stacktrace.Propagate(err, "failed to read input")
		}

		if input == "" {
			fmt.Println("No repo provided. Please enter a repo reference or press ESC to cancel.")
			continue
		}

		if !repo.LooksLikeRepoReference(input) {
			fmt.Println("Not a valid repo reference. Please try again.")
			continue
		}

		// Get default GitHub user now that we know we need to resolve a repo reference
		defaultGitHubUser := repo.GetDefaultGitHubUser()
		result, err := repo.ResolveAsRepoReference(context.Background(), agencDirpath, input, defaultGitHubUser)
		if err != nil {
			fmt.Printf("Invalid repo: %v\n", err)
			fmt.Println("Please try again.")
			continue
		}

		return result, nil
	}
}
