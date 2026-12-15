package cmd

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/mieubrisse/stacktrace"

	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/database"
	"github.com/odyssey/agenc/internal/server"
)

// ============================================================================
// Mission fzf picker infrastructure
// ============================================================================

// missionPickerEntry holds the display-ready fields for a mission in fzf pickers.
// Fields mirror the mission ls output to maintain visual consistency across commands.
type missionPickerEntry struct {
	MissionID  string
	LastPrompt string // formatted timestamp from last_user_prompt_at; "--" when nil
	ShortID    string
	Status     string // colorized status (RUNNING/STOPPED/ARCHIVED)
	Session    string // session name (truncated)
	Repo       string // display-formatted (may contain ANSI)
	IsAttached bool   // true if mission is currently linked into a non-pool tmux session
}

// shortIDPattern matches 8 hex characters (mission short ID).
var shortIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}$`)

// fullUUIDPattern matches a full UUID (8-4-4-4-12 hex format).
var fullUUIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// looksLikeMissionID returns true if the input appears to be a mission ID
// (either a short 8-char hex ID or a full UUID) rather than search terms.
func looksLikeMissionID(input string) bool {
	return shortIDPattern.MatchString(input) || fullUUIDPattern.MatchString(input)
}

// allLookLikeMissionIDs returns true if every element in the slice looks like
// a mission ID (short hex or full UUID).
func allLookLikeMissionIDs(inputs []string) bool {
	for _, input := range inputs {
		if !looksLikeMissionID(input) {
			return false
		}
	}
	return len(inputs) > 0
}

// buildMissionPickerEntries converts database missions to picker entries using
// the same formatting infrastructure as mission ls. The session name follows
// the same priority chain as tmux window title reconciliation:
// ResolvedSessionTitle (custom_title > agenc_custom_title > auto_summary) > prompt.
func buildMissionPickerEntries(missions []*database.Mission, sessionMaxLen int) []missionPickerEntry {
	cfg, _ := readConfig()
	entries := make([]missionPickerEntry, 0, len(missions))
	for _, m := range missions {
		sessionName := resolveSessionName(m)
		status := getMissionStatus(m.ID, m.Status, m.ClaudeState)
		repo := formatRepoDisplayForPicker(m.GitRepo, m.IsAdjutant, cfg)
		entries = append(entries, missionPickerEntry{
			MissionID:  m.ID,
			LastPrompt: formatLastPrompt(m.LastUserPromptAt, m.CreatedAt),
			ShortID:    m.ShortID,
			Status:     colorizeStatusForPicker(status),
			Session:    truncatePrompt(sessionName, sessionMaxLen),
			Repo:       repo,
			IsAttached: m.IsAttached,
		})
	}
	return entries
}

// filterLinkedMissions returns only running missions whose tmux pane is linked
// into the given tmux session.
func filterLinkedMissions(missions []*database.Mission, tmuxSession string) []*database.Mission {
	linkedPanes := getSessionPaneIDs(tmuxSession)
	var filtered []*database.Mission
	for _, m := range missions {
		if m.TmuxPane == nil {
			continue
		}
		if !linkedPanes[*m.TmuxPane] {
			continue
		}
		if !isMissionRunning(getMissionStatus(m.ID, m.Status, m.ClaudeState)) {
			continue
		}
		filtered = append(filtered, m)
	}
	return filtered
}

// getSessionPaneIDs returns the set of tmux pane IDs (without the "%" prefix)
// present in the given tmux session. Returns an empty map if the session doesn't
// exist or tmux is not running.
func getSessionPaneIDs(tmuxSession string) map[string]bool {
	out, err := exec.Command("tmux", "list-panes", "-s", "-t", tmuxSession, "-F", "#{pane_id}").Output()
	if err != nil {
		return map[string]bool{}
	}
	panes := make(map[string]bool)
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		panes[strings.TrimPrefix(line, "%")] = true
	}
	return panes
}

// filterRunningMissions returns only missions that are currently running.
func filterRunningMissions(missions []*database.Mission) []*database.Mission {
	var filtered []*database.Mission
	for _, m := range missions {
		if isMissionRunning(getMissionStatus(m.ID, m.Status, m.ClaudeState)) {
			filtered = append(filtered, m)
		}
	}
	return filtered
}

// ============================================================================
// Server client helpers
// ============================================================================

// serverClient returns an HTTP client connected to the AgenC server. All CLI
// commands that delegate work to the server use this. It resolves the agenc
// directory, ensures the server is running, and warns if the running server is
// a stale binary — it does NOT call ensureConfigured() or EnsureDirStructure().
// Its side effects (server fork, daemon cleanup, version check) all swallow
// their errors, so it stays safe to call from sandboxed environments that
// cannot write to ~/.agenc.
func serverClient() (*server.Client, error) {
	dirpath, err := config.GetAgencDirpath()
	if err != nil {
		return nil, stacktrace.Propagate(err, "failed to get agenc directory path")
	}
	ensureServerRunning()
	// Warn (once per invocation) if the running server is a stale binary from
	// before a Homebrew upgrade — this is the path mission creation flows
	// through, and a stale server silently breaks per-mission trust seeding.
	checkServerVersion(dirpath)
	socketFilepath := config.GetServerSocketFilepath(dirpath)
	return server.NewClient(socketFilepath), nil
}

// ============================================================================
// Config helpers
// ============================================================================

// getCurrentTmuxSessionName returns the name of the tmux session the caller
// is running in. Returns an empty string if not inside tmux or if the tmux
// server can't be reached (e.g. sandbox restriction).
//
// Used as a fallback by getCallingSessionName(); prefer that wrapper because
// it first reads the AGENC_CALLING_SESSION_NAME env var (which is captured at
// key-press time and survives popup/run-shell wrappers).
func getCurrentTmuxSessionName() string {
	if os.Getenv("TMUX") == "" {
		return ""
	}
	out, err := exec.Command("tmux", "display-message", "-p", "#{session_name}").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// getCallingSessionName returns the tmux session the user is currently
// attached to. For attach/detach, this is the authoritative answer to "which
// session should the mission window be linked/unlinked into?" — pane IDs are
// not, because a mission's pane can be linked into multiple sessions
// simultaneously.
//
// Prefers $AGENC_CALLING_SESSION_NAME (forwarded by the keybinding generator
// and palette dispatch from tmux's #{session_name} format at key-press time)
// over a direct `tmux display-message` query. The env var is preferred because
// it is captured in the user's client context — independent of any popup or
// run-shell wrapper the command may be running inside.
func getCallingSessionName() string {
	if session := os.Getenv(config.CallingSessionNameEnvVar); session != "" {
		return session
	}
	return getCurrentTmuxSessionName()
}

// rexBlockEnvVar is the variable Rex sets in every block it runs: the block's
// own ID, "block:<uuid>". Protected: see config.RexBlockEnvVar.
const rexBlockEnvVar = config.RexBlockEnvVar

// getCallerTarget returns what the CLI sends the server to say where the user
// is. Under tmux that is the session name, exactly as before, and pane is
// empty. With no tmux session, it is the Rex block the command runs in, and
// the server resolves that block's session (thin CLI: no rex call here). Both
// are empty outside any terminal backend.
func getCallerTarget() (session string, pane string) {
	if session := getCallingSessionName(); session != "" {
		return session, ""
	}
	return "", os.Getenv(rexBlockEnvVar)
}

// readConfig centralizes the config reading boilerplate. It returns the config
// only; use readConfigWithComments when the comment map is needed for write-back.
func readConfig() (*config.AgencConfig, error) {
	agencDirpath, err := ensureConfigured()
	if err != nil {
		return nil, err
	}
	checkServerVersion(agencDirpath)
	cfg, _, err := config.ReadAgencConfig(agencDirpath)
	if err != nil {
		return nil, stacktrace.Propagate(err, "failed to read config")
	}
	return cfg, nil
}

// readConfigWithComments reads the config and returns the comment map needed
// for write-back operations that preserve YAML comments.
// Also acquires an advisory file lock on config.yml.lock to prevent concurrent
// read-modify-write races. The returned release function MUST be called (via
// defer) when the caller is done writing — it releases the lock.
func readConfigWithComments() (*config.AgencConfig, yaml.CommentMap, func(), error) {
	agencDirpath, err := ensureConfigured()
	if err != nil {
		return nil, nil, nil, err
	}
	checkServerVersion(agencDirpath)

	release, err := config.AcquireConfigLock(agencDirpath)
	if err != nil {
		return nil, nil, nil, stacktrace.Propagate(err, "failed to acquire config lock")
	}

	cfg, cm, err := config.ReadAgencConfig(agencDirpath)
	if err != nil {
		release()
		return nil, nil, nil, stacktrace.Propagate(err, "failed to read config")
	}
	return cfg, cm, release, nil
}

// resolveCronID resolves a cron name or UUID to a cron ID using the server API.
// It first tries to match the argument as a cron name. If no match is found,
// it treats the argument as a UUID directly.
func resolveCronID(client *server.Client, nameOrID string) (string, error) {
	crons, err := client.ListCrons()
	if err != nil {
		return "", stacktrace.Propagate(err, "failed to list crons")
	}

	for _, c := range crons {
		if c.Name == nameOrID {
			if c.ID == "" {
				return "", stacktrace.NewError("cron job '%s' has no ID — re-create it or add an 'id' field to config.yml", nameOrID)
			}
			return c.ID, nil
		}
	}

	// No name match — treat as UUID. Check if it matches any known cron ID.
	for _, c := range crons {
		if c.ID == nameOrID {
			return nameOrID, nil
		}
	}

	return "", stacktrace.NewError("cron job '%s' not found", nameOrID)
}

// attachedDotForPicker returns a green dot when the mission is currently attached
// (linked into a tmux session outside the pool), or an empty string otherwise.
// The dot is a middle column in the picker table, so an empty value is safe —
// fzf's leading-whitespace stripping only affects the first column.
func attachedDotForPicker(isAttached bool) string {
	if isAttached {
		return ansiGreen + "●" + ansiReset
	}
	return ""
}

// forEachMissionID applies action to every mission ID in args, one at a time.
// Each argument is validated and resolved on its own; one that fails is
// reported on stderr and the rest still run. Arguments that resolve to the
// same mission are acted on once. It returns an error naming how many
// arguments failed, so the command exits non-zero when any did. verb is the
// past participle used in that error ("stopped", "archived", "removed").
func forEachMissionID(client *server.Client, args []string, verb string, action func(missionID string) error) error {
	seen := make(map[string]bool, len(args))
	failures := 0
	for _, arg := range args {
		if !looksLikeMissionID(arg) {
			fmt.Fprintf(os.Stderr, "Error: not a valid mission ID: %s\n", arg)
			failures++
			continue
		}
		missionID, err := client.ResolveMissionID(arg)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: failed to resolve mission ID %s: %v\n", arg, err)
			failures++
			continue
		}
		if seen[missionID] {
			continue
		}
		seen[missionID] = true
		if err := action(missionID); err != nil {
			fmt.Fprintf(os.Stderr, "Error: mission %s: %v\n", database.ShortID(missionID), err)
			failures++
		}
	}
	if failures > 0 {
		return stacktrace.NewError("%d of %d missions could not be %s", failures, len(args), verb)
	}
	return nil
}
