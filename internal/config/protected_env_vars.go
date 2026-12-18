package config

import "github.com/odyssey/agenc/internal/claudebin"

// OAuthTokenEnvVar carries the machine OAuth token into a mission's Claude
// process. Not an AGENC_-prefixed name because it is Claude Code's own, but
// AgenC is what sets it, which is what puts it in the protected set below.
const OAuthTokenEnvVar = "CLAUDE_CODE_OAUTH_TOKEN"

// ClaudeConfigDirEnvVar selects the directory Claude Code reads its user
// configuration from, defaulting to ~/.claude. AgenC forwards an existing value
// into the pool window but never sets one of its own under State Y.
//
// It is protected because of what that directory contains: settings.json, where
// every user-level hook on the machine is registered. Measured 2026-10-19 —
// running `claude` with this variable pointed at a directory holding a
// settings.json of my own ran MY SessionStart hook, and reported "Not logged in"
// because credentials resolve from there too. So whoever sets this chooses which
// hooks exist for the session. A mission able to set it would not merely
// masquerade past the machine's guards, it would REMOVE them from itself —
// including the night-time gate a reflection session is meant to be recognised
// by, which is the very thing this channel was built to serve. AgenC's own
// overlay survives, because --settings carries an absolute path, so such a
// mission would look perfectly healthy to AgenC while running unguarded.
const ClaudeConfigDirEnvVar = "CLAUDE_CONFIG_DIR"

// ProtectedEnvVars is the canonical list of environment variables AgenC sets
// into a mission's Claude process itself. It is the single place this set is
// written down, and two things read it:
//
//   - The spawn path DROPS these names from a mission's own `--env` variables
//     and then re-applies AgenC's own values on top. Both halves are needed.
//     Re-applying is what beats a value sitting in os.Environ(); dropping is
//     what handles a variable whose correct state is UNSET, which no appended
//     value can express. Together they are the actual guarantee, and they hold
//     however a value reached the mission record.
//   - `--env` validation refuses a name in this list, so a caller who names one
//     gets told at creation rather than discovering their value never took
//     effect. That is a courtesy, not the guarantee.
//
// MEMBERSHIP IS BY SET-SITE *OR* READ-SITE, not by "AgenC appends it". That
// distinction is load-bearing and was measured, not assumed. The three
// AGENC_CALLING_* names are never appended to a mission's Claude environment at
// all — the tmux palette sets them into a palette command's shell — yet they
// carry the worst consequence in this list, because the CLI READS them to decide
// which mission or session a command acts on. `mission rename` with no argument
// renames whatever AGENC_CALLING_MISSION_UUID names (cmd/mission_rename.go), and
// detach and stop resolve their target through AGENC_CALLING_SESSION_NAME
// (getCallingSessionName in cmd/mission_helpers.go). A mission able to set those
// could reach sideways into a PEER mission's lifecycle, including stopping it.
// A registry built only from append-sites would have omitted exactly those three.
//
// RexBlockEnvVar (REX_BLOCK) is in the list for the same reason. Rex sets it in
// every block, and outside tmux the CLI sends it as the calling pane, from which
// the server resolves the session that attach and detach act on
// (getCallerTarget in cmd/mission_helpers.go). It is re-applied from the
// wrapper's own environment, which Rex set, so the mission's Claude keeps the
// true block ID; under tmux it is absent and stays absent.
//
// WHICH MECHANISM PROTECTS WHICH NAME differs, because AgenC does not set all of
// these on every install. Measured on the real production install: a mission's
// Claude has only AGENC_MISSION_SOURCE and AGENC_MISSION_UUID.
//
//   - Override case — AgenC has a value, so the re-application wins it back:
//     AGENC_MISSION_UUID (from the mission ID), AGENC_MISSION_SOURCE and
//     AGENC_MISSION_SOURCE_METADATA (os.Setenv in `mission resume
//     --run-wrapper`). The drop makes it moot but the ordering also holds.
//   - Introduce case — AgenC has NO value on a default install, so only the
//     DROP protects: AGENC_DIRPATH, AGENC_TEST_ENV (both exported by
//     Server.tmuxEnvPrefix, which returns "" unless the install is namespaced),
//     the three AGENC_CALLING_* names (never in a mission's environment), and
//     OAuthTokenEnvVar (appended only when a token file exists, which under
//     State Y it does not). For these there is nothing to append, and "absent"
//     IS the correct state — so the protection cannot come from ordering.
//
// Note what this deliberately does NOT do: it never invents a value. A protected
// name absent from AgenC's own environment stays absent in the mission's. The
// tempting "fix" of appending AGENC_DIRPATH=<resolved> would newly define that
// variable in every production mission, where today it is unset and path
// construction falls back to ~/.agenc through GetAgencDirpath. That may even be
// an improvement, but it would be a behaviour change arriving as a side effect of
// a reorder, so it is left as its own decision.
// TestBuildClaudeCmdProtectsIntroduceCaseWithoutInventingValues pins both halves.
//
// ADDING AN ENVIRONMENT VARIABLE: if AgenC sets OR reads it in a mission's
// context, add it here too. `TestProtectedEnvVarsCoversEveryAgencEnvVar` scans
// the whole repository for AGENC_-prefixed names — which catches read-sites as
// well as set-sites, since reading one requires naming it — and fails naming any
// that is missing, with the file it was found in. That is the whole reason this
// is a list in one place rather than a check scattered across call sites.
//
// WHAT THE SCAN SEES: an AGENC_ name anywhere inside a string literal in a
// non-test Go file — on its own ("AGENC_MISSION_UUID") or embedded in a larger
// string ("agenc mission send claude-update $AGENC_MISSION_UUID Stop", the
// spelling every state-tracking hook command uses) — and an AGENC_ name anywhere
// on a non-comment line of a .sh file ("${AGENC_DIRPATH:-}").
//
// WHAT THE SCAN DOES NOT SEE. A name that reaches the code only in one of these
// shapes is NOT held to this list by any test, and has to be added by hand:
//
//   - A name outside the AGENC_ prefix. OAuthTokenEnvVar, ClaudeConfigDirEnvVar
//     and RexBlockEnvVar are outside it and are held only by their entries
//     here, so another such name would need the scan taught about it.
//     CLAUDE_CONFIG_DIR, the most serious entry here, was caught by human review,
//     not by a test.
//   - A name assembled at run time rather than written whole: "AGENC_" + suffix,
//     or fmt.Sprintf("AGENC_%s", ...). Nothing in the codebase is written that way.
//   - A name written only in a file that is neither non-test Go nor .sh — any
//     other file at all. Today that includes the Makefile (whose agenc-test
//     wrapper exports AGENC_DIRPATH and AGENC_TEST_ENV), the extensionless
//     shell scripts under .githooks/ and scripts/hooks/, and the embedded
//     mission prompts in internal/claudeconfig (prime_content.md,
//     prime_preamble.md, adjutant_claude.md), which tell a mission's agent to
//     read $AGENC_DIRPATH and $AGENC_MISSION_UUID.
//   - A name written only inside a Go string literal as prose shorthand, such
//     as "the AGENC_CALLING_* names", is the opposite case: the scan reads it
//     as the name AGENC_CALLING_ and fails. That fails safe; reword the string.
//   - A name written only in a _test.go file, which is excluded because a test
//     may name a variable to probe it.
//   - A name written only in a Go comment, or on a .sh line whose first
//     non-blank character is `#` — including a heredoc line that starts with `#`.
//
// TestAgencEnvVarNameScanCoverage pins which of these shapes the scan sees, so
// this list and the scan cannot quietly disagree.
//
// claudebin.EnvVar (AGENC_CLAUDE_BIN) is in the list by read-site: it outranks
// every other way of finding claude, so it chooses which binary AgenC itself
// runs wherever it is read (the wrapper, the server, `agenc token setup`).
// AgenC sets it only in the wrapper's start command, to the path the server
// resolved, and the wrapper unsets it on start, so Claude's environment never
// carries AgenC's value; the drop keeps a mission's `--env` from naming the
// binary that later AgenC commands run.
//
// DELIBERATELY NOT INCLUDED. Each of these can be set through `--env`, and the
// line is "AgenC sets it" rather than "AgenC depends on it" — the former is a
// set that terminates and can be enforced, the latter is open-ended.
//
//   - PATH, HOME, TMUX, TMUX_PANE, EDITOR and the rest of the base process
//     environment. The line is what a name lets a mission reach. The names in
//     this list let a mission either masquerade to AgenC's own gates
//     (AGENC_MISSION_SOURCE) or aim an AgenC command at a DIFFERENT mission
//     (the AGENC_CALLING_* names) — both cross a boundary out of the mission.
//     The base-environment names only let a mission damage ITSELF: a bad PATH
//     breaks its own state hooks, a bad EDITOR misruns its own `mission draft`.
//     A mission's Claude can already run arbitrary commands, so affecting
//     itself is not a capability `--env` adds, and enumerating everything a
//     mission depends on has no natural end.
//
//     TMUX and TMUX_PANE were CHECKED rather than assumed, because the obvious
//     worry is that they could retarget an operation the way the calling names
//     do. They
//     cannot: TMUX is read only as a presence test (`os.Getenv("TMUX") == ""`
//     in getCurrentTmuxSessionName), and the session it then acts on comes from
//     asking the tmux server via `tmux display-message`, not from the variable.
//     TMUX_PANE is read by the wrapper, which is the mission's PARENT process
//     and does not inherit the mission's `--env`. If a future change makes one
//     of these choose a target, it belongs in this list.
//
//     PATH, HOME and EDITOR are excluded by REASONING, not by measurement, and
//     the asymmetry is worth keeping visible. CLAUDE_CONFIG_DIR sat on this
//     list for exactly the same reason and was WRONG: measuring it showed it
//     selects the machine's hooks rather than just the mission's own
//     behaviour. Treat this paragraph as a hypothesis not yet falsified, not
//     as a finding.
var ProtectedEnvVars = []string{
	MissionUUIDEnvVar,
	MissionSourceEnvVar,
	MissionSourceMetadataEnvVar,
	SkipSetupEnvVar,
	agencDirpathEnvVar,
	TestEnvVar,
	CallingMissionUUIDEnvVar,
	CallingSessionNameEnvVar,
	RexBlockEnvVar,
	CallingPaneIDEnvVar,
	OAuthTokenEnvVar,
	ClaudeConfigDirEnvVar,
	claudebin.EnvVar,
}

// protectedEnvVarSet is ProtectedEnvVars keyed for lookup, built once.
var protectedEnvVarSet = buildProtectedEnvVarSet()

func buildProtectedEnvVarSet() map[string]bool {
	set := make(map[string]bool, len(ProtectedEnvVars))
	for _, name := range ProtectedEnvVars {
		set[name] = true
	}
	return set
}

// AgencDirpathEnvVarName returns the name of the variable carrying the AgenC
// base directory. The constant itself is package-private because path
// construction is supposed to flow through GetAgencDirpath rather than through
// the environment; this exposes only the name, for callers reasoning about the
// protected set.
func AgencDirpathEnvVarName() string {
	return agencDirpathEnvVar
}

// IsProtectedEnvVar reports whether AgenC owns this environment variable, and
// therefore whether a value a caller gives it is dropped at spawn.
func IsProtectedEnvVar(name string) bool {
	return protectedEnvVarSet[name]
}
