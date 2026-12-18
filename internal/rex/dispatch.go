package rex

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/mieubrisse/stacktrace"

	"github.com/odyssey/agenc/internal/config"
)

// PlanKind says how a palette command runs under Rex.
type PlanKind int

const (
	// PlanArgv runs Argv as a program, with no terminal of its own.
	PlanArgv PlanKind = iota
	// PlanLayer runs Argv in a floating layer of size W x H (fractions of the
	// window), the Rex counterpart of tmux display-popup.
	PlanLayer
	// PlanSplitShell splits the caller's block and starts the user's shell.
	PlanSplitShell
	// PlanSplitArgv splits the caller's block and runs Argv in it.
	PlanSplitArgv
	// PlanNewTab opens a new window running the user's shell.
	PlanNewTab
	// PlanShell runs the command text through `sh -c`, as tmux's run-shell did.
	PlanShell
	// PlanCreateMission creates a mission through the server before returning,
	// and prints where its window landed, so Rex can switch to it.
	PlanCreateMission
	// PlanUnsupported cannot run under Rex; the palette hides it.
	PlanUnsupported
)

// Plan is how one palette command runs under Rex. Argv elements may contain
// the literal token "$AGENC_CALLING_MISSION_UUID", which the dispatcher
// replaces with the mission UUID as a whole argument (never through a shell).
// MissionDir means the working directory is the calling mission's agent/ dir.
type Plan struct {
	Kind       PlanKind
	Argv       []string
	Create     CreateSpec
	W, H       float64
	MissionDir bool
}

// CreateSpec is what a PlanCreateMission command asks the server to create.
type CreateSpec struct {
	Repo     string
	Adjutant bool
	Prompt   string
}

const missionUUIDToken = "$" + config.CallingMissionUUIDEnvVar

var builtinPlans = map[string]Plan{
	"quickClaude":       {Kind: PlanCreateMission},
	"talkToAgenc":       {Kind: PlanCreateMission, Create: CreateSpec{Adjutant: true}},
	"detachMission":     {Kind: PlanArgv, Argv: []string{"agenc", "mission", "detach", missionUUIDToken}},
	"stopMission":       {Kind: PlanArgv, Argv: []string{"agenc", "mission", "stop", missionUUIDToken}},
	"reloadMission":     {Kind: PlanArgv, Argv: []string{"agenc", "mission", "reload", missionUUIDToken}},
	"sendFeedback":      {Kind: PlanCreateMission, Create: CreateSpec{Adjutant: true, Prompt: "I'd like to send feedback about AgenC"}},
	"starAgenc":         {Kind: PlanArgv, Argv: []string{"agenc", "star"}},
	"showNotifications": {Kind: PlanLayer, Argv: []string{"agenc", "notification", "manage"}, W: 0.95, H: 0.90},
	"switchMission":     {Kind: PlanLayer, Argv: []string{"agenc", "mission", "attach"}, W: 0.85, H: 0.80},
	"newMission":        {Kind: PlanLayer, Argv: []string{"agenc", "mission", "new"}, W: 0.68, H: 0.63},
	"renameSession":     {Kind: PlanLayer, Argv: []string{"agenc", "mission", "rename", missionUUIDToken}, W: 0.68, H: 0.63},
	"removeMission":     {Kind: PlanLayer, Argv: []string{"agenc", "mission", "rm"}, W: 0.68, H: 0.63},
	"nukeMissions":      {Kind: PlanLayer, Argv: []string{"agenc", "mission", "nuke"}, W: 0.68, H: 0.63},
	"stashWorkspace":    {Kind: PlanLayer, Argv: []string{"agenc", "stash", "push"}, W: 0.68, H: 0.63},
	"restoreWorkspace":  {Kind: PlanLayer, Argv: []string{"agenc", "stash", "pop"}, W: 0.68, H: 0.63},
	"sideShell":         {Kind: PlanSplitShell, MissionDir: true},
	// Known gap: tmux's version split with -d (no focus) and then entered copy-mode; this one focuses the split and has no copy-mode.
	"draft":           {Kind: PlanSplitArgv, Argv: []string{"agenc", "mission", "draft", missionUUIDToken}},
	"shell":           {Kind: PlanNewTab, MissionDir: true},
	"copyMissionUuid": {Kind: PlanShell},
	"exitTmux":        {Kind: PlanUnsupported},
}

const openRepoPrefix = "open-repo-"

// PlanFor decides how a palette command runs under Rex. A builtin still
// carrying its default command uses the plan table; a builtin the user
// overrode, and every custom command, runs as `sh -c` unless it mentions tmux,
// which Rex cannot run.
func PlanFor(cmd config.ResolvedPaletteCommand) Plan {
	plan := planFor(cmd)
	// Callers substitute into Argv; never hand out the table's backing array.
	plan.Argv = slices.Clone(plan.Argv)
	return plan
}

func planFor(cmd config.ResolvedPaletteCommand) Plan {
	if def, ok := config.BuiltinPaletteCommands[cmd.Name]; ok && def.Command != nil && *def.Command == cmd.Command {
		if plan, ok := builtinPlans[cmd.Name]; ok {
			return plan
		}
		// A builtin with no table entry must not fall through to sh -c when it
		// needs tmux: hide it until someone writes its plan.
		if strings.Contains(cmd.Command, "tmux") {
			return Plan{Kind: PlanUnsupported}
		}
		return Plan{Kind: PlanShell}
	}
	if !cmd.IsBuiltin && strings.HasPrefix(cmd.Name, openRepoPrefix) &&
		strings.HasPrefix(cmd.Command, "agenc mission new ") {
		return Plan{Kind: PlanCreateMission, Create: CreateSpec{Repo: strings.TrimPrefix(cmd.Name, openRepoPrefix)}}
	}
	if strings.Contains(cmd.Command, "tmux") {
		return Plan{Kind: PlanUnsupported}
	}
	return Plan{Kind: PlanShell}
}

// Runner makes the Rex calls the plans need. Every invocation is a fixed argv.
type Runner struct {
	run func(stdin []byte, args ...string) ([]byte, error)
}

// NewRunner returns a Runner that shells out to rex, each call bounded by
// rexCallTimeout. Runner.rex adds the
// leading --autostart=false, so AgenC never starts a Rex server.
func NewRunner() Runner {
	return Runner{run: runRex}
}

// rex prefixes --autostart=false so a Runner built around a fake run function
// holds the same guarantee as NewRunner.
func (r Runner) rex(stdin []byte, args ...string) ([]byte, error) {
	return r.run(stdin, append([]string{"--autostart=false"}, args...)...)
}

// OpenLayer opens a floating layer over the caller's window running argv,
// centred, sized w x h as fractions of the window. env must carry PATH: a
// block created through the API does not inherit the caller's.
func (r Runner) OpenLayer(callerBlock string, argv []string, env map[string]string, w, h float64) error {
	out, err := r.rex(nil, "block", "inspect", callerBlock, "--json")
	if err != nil {
		return stacktrace.Propagate(err, "failed to inspect Rex block '%v'", callerBlock)
	}
	info, err := parseBlockInspect(out)
	if err != nil {
		return err
	}
	if info.Block.WindowID == "" {
		return stacktrace.NewError("Rex block '%v' reports no window", callerBlock)
	}
	body := map[string]any{
		"window_id": info.Block.WindowID,
		"bounds":    []float64{(1 - w) / 2, (1 - h) / 2, w, h},
		"focus":     true,
		"layout": map[string]any{
			"block": map[string]any{
				"flavor":  "com.superlogical.terminal.shell",
				"label":   "agenc",
				"options": map[string]any{"command": argv, "env": env},
			},
		},
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return stacktrace.Propagate(err, "failed to encode the Rex layer request")
	}
	if _, err := r.rex(payload, "api", "call", "-s", callerBlock, "session.new_layer", "-"); err != nil {
		return stacktrace.Propagate(err, "failed to open a Rex layer")
	}
	return nil
}

// Split splits the caller's block to the right, in cwd (Rex's default when
// cwd is empty). With a non-empty argv the new block runs it; otherwise it
// starts the user's shell.
func (r Runner) Split(callerBlock, cwd string, argv []string, env map[string]string) error {
	args := []string{"split", "-b", callerBlock, "--split=right"}
	args = append(args, cwdArgs(cwd)...)
	args = append(args, envArgs(env)...)
	if len(argv) > 0 {
		args = append(args, "--")
		args = append(args, argv...)
	}
	if _, err := r.rex(nil, args...); err != nil {
		return stacktrace.Propagate(err, "failed to split Rex block '%v'", callerBlock)
	}
	return nil
}

// NewTab opens a new window in session running the user's shell in cwd
// (Rex's default when cwd is empty).
func (r Runner) NewTab(session, cwd string, env map[string]string) error {
	args := []string{"run", "-s", session}
	args = append(args, cwdArgs(cwd)...)
	args = append(args, envArgs(env)...)
	if _, err := r.rex(nil, args...); err != nil {
		return stacktrace.Propagate(err, "failed to open a Rex tab in session '%v'", session)
	}
	return nil
}

// cwdArgs is "-c cwd", or nothing for an empty cwd: `-c ""` is not "the
// caller's directory".
func cwdArgs(cwd string) []string {
	if cwd == "" {
		return nil
	}
	return []string{"-c", cwd}
}

// envArgs renders env as repeated --env K=V arguments, sorted for stable argv.
func envArgs(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var args []string
	for _, k := range keys {
		args = append(args, "--env", fmt.Sprintf("%s=%s", k, env[k]))
	}
	return args
}
