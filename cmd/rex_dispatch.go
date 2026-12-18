package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/mieubrisse/stacktrace"
	"github.com/spf13/cobra"
	"golang.org/x/sys/unix"

	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/rex"
	"github.com/odyssey/agenc/internal/server"
)

var rexDispatchCmd = &cobra.Command{
	Use:    dispatchCmdStr + " -- <command-name>",
	Short:  "Run one AgenC palette command under Rex",
	Hidden: true,
	Long: `Runs the palette command named by the argument, the Rex counterpart of the
tmux palette handing a command to run-shell.

The calling mission is resolved from --block through the server. A
mission-scoped command with no mission behind --block exits 3 and prints
"No AgenC mission in this pane". An unknown name, or a command that cannot
run under Rex, exits 1.

Quick Claude, Talk to AgenC, Send Feedback and Open <repo> create their
mission before this command returns, and print its Rex location (session and
window) as one line of JSON on stdout. Other builtins run their Rex plan: a
program started in the background, a floating layer, a split of the calling
block, or a new tab in --session. A custom command, or a builtin you
overrode, runs as "sh -c COMMAND", as run-shell ran it. Output from background
commands is appended to the palette log. A background command that fails within
a few seconds makes this command fail with the command's error text, so Rex
shows it; one still running by then is left to run, and a later failure is only
in the palette log.

This command is called by the agenc.lua that "agenc rex inject" writes; it is
not meant to be run by hand.`,
	Args: cobra.ExactArgs(1),
	RunE: runRexDispatch,
}

var (
	rexDispatchBlock   string
	rexDispatchSession string
)

func init() {
	rexDispatchCmd.Flags().StringVar(&rexDispatchBlock, rexBlockFlagName, "", "the calling Rex block (block:<uuid>)")
	rexDispatchCmd.Flags().StringVar(&rexDispatchSession, rexSessionFlagName, "", "the calling Rex session, for commands that open a tab")
	rexCmd.AddCommand(rexDispatchCmd)
}

// errRexNoMission is what a mission key pressed outside a mission reports. Rex
// shows the action's stderr to whoever pressed the key.
// It is a sentence for a person, printed as is, so it is capitalised.
var errRexNoMission = errors.New("No AgenC mission in this pane") //nolint:staticcheck // ST1005: user-facing message, shown verbatim

// errRexNeedsTab is what a key pressed outside a Rex terminal tab reports. It
// names no flag, because the person reading it may be on a phone and cannot
// act on one.
func errRexNeedsTab(name string) error {
	return fmt.Errorf("%q can only run from a terminal tab in Rex. Open this from a terminal tab in Rex.", name) //nolint:staticcheck // ST1005: user-facing message, shown verbatim
}

// rexServerDefaultPATH is the Rex server's own PATH (read from the server
// process). It is the floor when the caller supplied none: a layer or split
// created through Rex does not inherit the caller's PATH.
const rexServerDefaultPATH = "/usr/bin:/bin:/usr/sbin:/sbin"

// rexDroppedEnvVars never reach a dispatched command. TMUX and TMUX_PANE would
// make getCallerTarget pick a stale tmux session over the Rex block, as would a
// leftover AGENC_CALLING_SESSION_NAME; a leftover mission UUID must not reach
// an unscoped command.
var rexDroppedEnvVars = []string{"TMUX", "TMUX_PANE", config.CallingSessionNameEnvVar, config.CallingMissionUUIDEnvVar}

// rexPlanRunner is the part of rex.Runner dispatch uses, so tests can record
// the calls.
type rexPlanRunner interface {
	OpenLayer(callerBlock string, argv []string, env map[string]string, w, h float64) error
	Split(callerBlock, cwd string, argv []string, env map[string]string) error
	NewTab(session, cwd string, env map[string]string) error
}

type rexDispatcher struct {
	agencDirpath string
	// agencPath replaces a plan argv's leading "agenc", so the command runs
	// the binary agenc.lua invoked rather than whatever PATH finds first.
	agencPath      string
	environ        []string
	runner         rexPlanRunner
	resolveMission func(block string) string
	// start launches argv, the palette command name, in the background with
	// env.
	start func(name string, argv []string, env []string) error
	// create creates a mission through the server.
	create func(server.CreateMissionRequest) (*server.MissionResponse, error)
	// stdout receives the location a mission-creating command prints.
	stdout io.Writer
}

func runRexDispatch(cmd *cobra.Command, args []string) error {
	err := newRexDispatcher().dispatch(args[0], rexDispatchBlock, rexDispatchSession)
	if rexDispatchExitCode(err) == 3 {
		fmt.Fprintln(os.Stderr, errRexNoMission)
		os.Exit(3)
	}
	if err != nil {
		failRexAction(err)
	}
	return nil
}

// rexActionFailureMessage is what Rex shows when an action fails: the plain
// cause, with none of the Go stack frames stacktrace's default format adds.
// The generated agenc.lua raises the whole of stderr, and that is what an
// iPhone user reads.
func rexActionFailureMessage(err error) string {
	return stacktrace.RootCause(err).Error()
}

// failRexAction prints err as one plain line on stderr and exits 1.
func failRexAction(err error) {
	fmt.Fprintln(os.Stderr, rexActionFailureMessage(err))
	os.Exit(1)
}

func newRexDispatcher() rexDispatcher {
	agencDirpath, _ := config.GetAgencDirpath()
	agencPath, err := os.Executable()
	if err != nil {
		agencPath = ""
	}
	logFilepath := config.GetPaletteLogFilepath(agencDirpath)
	return rexDispatcher{
		agencDirpath:   agencDirpath,
		agencPath:      agencPath,
		environ:        os.Environ(),
		runner:         rex.NewRunner(),
		resolveMission: resolveMissionUUIDForPane,
		start: func(name string, argv []string, env []string) error {
			return startDetachedToLog(name, argv, env, logFilepath)
		},
		create: func(req server.CreateMissionRequest) (*server.MissionResponse, error) {
			client, err := serverClient()
			if err != nil {
				return nil, err
			}
			return client.CreateMissionResponse(req)
		},
		stdout: os.Stdout,
	}
}

// rexDispatchExitCode maps a dispatch result to the process exit code.
func rexDispatchExitCode(err error) int {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, errRexNoMission):
		return 3
	default:
		return 1
	}
}

// dispatch runs the palette command name for the caller in block and session.
func (d rexDispatcher) dispatch(name, block, session string) error {
	entry, err := findRexPaletteCommand(name)
	if err != nil {
		return err
	}
	plan := rex.PlanFor(entry)
	if plan.Kind == rex.PlanUnsupported {
		return fmt.Errorf("palette command %q cannot run under Rex", name)
	}

	missionUUID := ""
	if block != "" {
		missionUUID = d.resolveMission(block)
	}
	scoped := entry.IsMissionScoped() || plan.MissionDir || slices.Contains(plan.Argv, rexMissionUUIDToken)
	if scoped && missionUUID == "" {
		return errRexNoMission
	}
	if !scoped {
		missionUUID = ""
	}

	argv, err := substituteMissionUUID(plan.Argv, missionUUID)
	if err != nil {
		return err
	}
	if len(argv) > 0 && argv[0] == agencCmdStr && d.agencPath != "" {
		argv[0] = d.agencPath
	}
	cwd := ""
	if plan.MissionDir {
		cwd = config.GetMissionAgentDirpath(d.agencDirpath, missionUUID)
	}
	env := rexDispatchEnv(d.agencDirpath, block, missionUUID, environValue(d.environ, "PATH"), environValue(d.environ, "EDITOR"))
	return d.run(name, entry, plan, argv, cwd, env, block, session)
}

// run carries out plan with argv and env already resolved.
func (d rexDispatcher) run(name string, entry config.ResolvedPaletteCommand, plan rex.Plan, argv []string, cwd string, env map[string]string, block, session string) error {
	switch plan.Kind {
	case rex.PlanCreateMission:
		loc, err := rexCreateMission(d.create, plan.Create, block)
		if err != nil {
			return err
		}
		return writeRexMissionLocation(d.stdout, loc)
	case rex.PlanArgv:
		return d.start(name, argv, rexChildEnviron(d.environ, env))
	case rex.PlanShell:
		// The user's own command text, run as tmux run-shell ran it. Nothing
		// AgenC builds is spliced into it; the caller travels in env.
		return d.start(name, []string{"sh", "-c", entry.Command}, rexChildEnviron(d.environ, env))
	case rex.PlanNewTab:
		if session == "" {
			return errRexNeedsTab(name)
		}
		return d.runner.NewTab(session, cwd, rexInteractiveEnv(env))
	}

	if block == "" {
		return errRexNeedsTab(name)
	}
	switch plan.Kind {
	case rex.PlanLayer:
		return d.runner.OpenLayer(block, argv, env, plan.W, plan.H)
	case rex.PlanSplitShell:
		return d.runner.Split(block, cwd, nil, rexInteractiveEnv(env))
	case rex.PlanSplitArgv:
		return d.runner.Split(block, cwd, argv, env)
	}
	return fmt.Errorf("palette command %q has no Rex plan", name)
}

// findRexPaletteCommand looks name up among every resolved palette command,
// whatever its title or scope: a key can be bound to a command with no
// palette title, and a mission command pressed outside a mission must report
// that, not "unknown". "Open <repo>" entries come from the repo library.
func findRexPaletteCommand(name string) (config.ResolvedPaletteCommand, error) {
	agencDirpath, err := config.GetAgencDirpath()
	if err != nil {
		return config.ResolvedPaletteCommand{}, stacktrace.Propagate(err, "failed to get agenc dirpath")
	}
	cfg, _, err := config.ReadAgencConfig(agencDirpath)
	if err != nil {
		return config.ResolvedPaletteCommand{}, stacktrace.Propagate(err, "failed to read config for palette commands")
	}
	for _, cmd := range cfg.GetResolvedPaletteCommands() {
		if cmd.Name == name {
			return cmd, nil
		}
	}
	entries, err := buildPaletteEntries("")
	if err != nil {
		return config.ResolvedPaletteCommand{}, err
	}
	for _, entry := range entries {
		if entry.Name == name {
			return entry, nil
		}
	}
	return config.ResolvedPaletteCommand{}, fmt.Errorf("unknown palette command %q", name)
}

// rexMissionUUIDToken is the literal argv element rex plans use for the
// calling mission's UUID.
const rexMissionUUIDToken = "$" + config.CallingMissionUUIDEnvVar

// substituteMissionUUID returns a copy of argv with every element exactly
// equal to the token replaced by missionUUID. A substring is never touched,
// argv itself is never modified, and if the token is present without a usable
// UUID it refuses rather than pass "" or the token on.
func substituteMissionUUID(argv []string, missionUUID string) ([]string, error) {
	out := slices.Clone(argv)
	for i, arg := range out {
		if arg != rexMissionUUIDToken {
			continue
		}
		if missionUUID == "" || missionUUID == rexMissionUUIDToken {
			return nil, errRexNoMission
		}
		out[i] = missionUUID
	}
	return out, nil
}

// rexDispatchEnv is the environment AgenC sets for a dispatched command, the
// Rex counterpart of buildPaletteDispatchCommand's exports. PATH is always
// present: a layer or split does not inherit the caller's. EDITOR, the one
// agenc rex inject captured, is passed when set, resolved by rexResolveEditor,
// so Side Draft opens the user's editor as it does under tmux.
func rexDispatchEnv(agencDirpath, block, missionUUID, path, editor string) map[string]string {
	if path == "" {
		path = rexServerDefaultPATH
	}
	env := map[string]string{"PATH": path}
	if editor != "" {
		env["EDITOR"] = rexResolveEditor(editor, path)
	}
	if block != "" {
		env[config.CallingPaneIDEnvVar] = block
		env[config.RexBlockEnvVar] = block
	}
	if missionUUID != "" {
		env[config.CallingMissionUUIDEnvVar] = missionUUID
	}
	if agencDirpath != "" && config.GetNamespaceSuffix(agencDirpath) != "" {
		env["AGENC_DIRPATH"] = agencDirpath
		if config.IsTestEnv() {
			env[config.TestEnvVar] = "1"
		}
	}
	return env
}

// rexResolveEditor returns editor with its first word replaced by the
// executable it names on path, the same search exec.LookPath makes against
// the process's PATH. A Rex split puts its login PATH before the one AgenC
// passes, so a bare name would otherwise resolve to a different binary, or
// none. A first word holding a slash, or one path does not find, is left as
// it is, and the rest of the value is kept byte for byte. So is a value whose
// resolved path holds whitespace: agenc mission draft splits EDITOR with
// strings.Fields, which would cut such a path in two.
func rexResolveEditor(editor, path string) string {
	start := strings.IndexFunc(editor, func(r rune) bool { return !unicode.IsSpace(r) })
	if start < 0 {
		return editor
	}
	end := strings.IndexFunc(editor[start:], unicode.IsSpace)
	if end < 0 {
		end = len(editor)
	} else {
		end += start
	}
	name := editor[start:end]
	if strings.Contains(name, "/") {
		return editor
	}
	for _, dir := range filepath.SplitList(path) {
		// A relative entry would depend on the split's directory; skip it.
		if !filepath.IsAbs(dir) {
			continue
		}
		candidate := filepath.Join(dir, name)
		if !rexIsExecutable(candidate) {
			continue
		}
		if strings.IndexFunc(candidate, unicode.IsSpace) >= 0 {
			return editor
		}
		return editor[:start] + candidate + editor[end:]
	}
	return editor
}

// rexIsExecutable is exec.LookPath's test on Unix: not a directory, and
// executable by this process's effective user, falling back to any exec bit
// only where that check is unavailable.
func rexIsExecutable(file string) bool {
	info, err := os.Stat(file)
	if err != nil || info.IsDir() {
		return false
	}
	err = unix.Faccessat(unix.AT_FDCWD, file, unix.X_OK, unix.AT_EACCESS)
	if err == nil || (err != syscall.ENOSYS && err != syscall.EPERM) {
		return err == nil
	}
	return info.Mode()&0111 != 0
}

// rexInteractiveEnvVars are the only variables an interactive shell (a split
// or tab running the user's shell) receives. The caller's pane, block and
// mission stay out: in that shell, `agenc mission rename` with no argument
// would otherwise act on the calling mission, and tmux's split-window never
// carried them either. Rex gives the new block its own REX_BLOCK.
var rexInteractiveEnvVars = []string{"PATH", "AGENC_DIRPATH", config.TestEnvVar}

// rexInteractiveEnv is env cut down to rexInteractiveEnvVars.
func rexInteractiveEnv(env map[string]string) map[string]string {
	out := map[string]string{}
	for _, k := range rexInteractiveEnvVars {
		if v, ok := env[k]; ok {
			out[k] = v
		}
	}
	return out
}

// rexChildEnviron is base without rexDroppedEnvVars and without any key env
// sets, followed by env in sorted order, so each key appears once.
func rexChildEnviron(base []string, env map[string]string) []string {
	var out []string
	for _, kv := range base {
		key, _, _ := strings.Cut(kv, "=")
		if _, overridden := env[key]; overridden || slices.Contains(rexDroppedEnvVars, key) {
			continue
		}
		out = append(out, kv)
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, k+"="+env[k])
	}
	return out
}

func environValue(environ []string, key string) string {
	for _, kv := range environ {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			return v
		}
	}
	return ""
}

// rexBackgroundGrace is how long dispatch waits for a background command
// before detaching it. A command that fails within it fails the Rex action,
// so whoever pressed the key sees the error, including on the iPhone, which
// has no way to read the palette log. It sits well inside the 25 seconds the
// generated agenc.lua allows dispatch. A variable so tests can shorten it.
var rexBackgroundGrace = 3 * time.Second

// rexFailureTextMaxRunes caps the command output quoted in a failure.
const rexFailureTextMaxRunes = 300

// startDetachedToLog starts argv, the palette command name, in its own
// session with stdout and stderr appended to logFilepath, as tmux run-shell
// -b did. It then waits up to rexBackgroundGrace: a non-zero exit in that
// time is returned as an error quoting what the command appended to the log;
// a zero exit, or a command still running, returns nil. The new session keeps
// a still-running child alive after the Rex action that ran `agenc rex
// dispatch` returns.
func startDetachedToLog(name string, argv []string, env []string, logFilepath string) error {
	if err := os.MkdirAll(filepath.Dir(logFilepath), 0755); err != nil {
		return stacktrace.Propagate(err, "failed to create the palette log directory")
	}
	logFile, err := os.OpenFile(logFilepath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return stacktrace.Propagate(err, "failed to open the palette log '%s'", logFilepath)
	}
	defer logFile.Close()
	// Only what this child appends is quoted, never an earlier run's output.
	var logOffset int64
	if info, statErr := logFile.Stat(); statErr == nil {
		logOffset = info.Size()
	}

	child := exec.Command(argv[0], argv[1:]...)
	child.Env = env
	child.Stdout = logFile
	child.Stderr = logFile
	child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := child.Start(); err != nil {
		return stacktrace.Propagate(err, "failed to start '%s'", argv[0])
	}

	// The goroutine owns the only Wait. If the timer wins it keeps waiting, so
	// the child is reaped when it exits while this process lives; once this
	// process exits, the orphaned child is reparented to launchd, which reaps
	// it. Process.Release is never called, as it must not race a pending Wait.
	exited := make(chan error, 1)
	go func() { exited <- child.Wait() }()
	timer := time.NewTimer(rexBackgroundGrace)
	defer timer.Stop()
	select {
	case waitErr := <-exited:
		if waitErr == nil {
			return nil
		}
		return fmt.Errorf("%s failed: %s", name, rexBackgroundFailureText(waitErr, logFilepath, logOffset))
	case <-timer.C:
		return nil
	}
}

// rexBackgroundFailureText is what a failed background command appended to
// the palette log from offset, without stack-frame lines, joined with "; "
// and capped. With nothing usable it names the exit status and the log.
func rexBackgroundFailureText(waitErr error, logFilepath string, offset int64) string {
	var lines []string
	if appended, err := readFileFrom(logFilepath, offset); err == nil {
		for _, line := range strings.Split(appended, "\n") {
			if strings.HasPrefix(line, " --- at ") {
				continue
			}
			if line = strings.TrimSpace(line); line != "" {
				lines = append(lines, line)
			}
		}
	}
	if len(lines) == 0 {
		return fmt.Sprintf("%s; see %s", waitErr.Error(), logFilepath)
	}
	text := []rune(strings.Join(lines, "; "))
	if len(text) > rexFailureTextMaxRunes {
		text = text[:rexFailureTextMaxRunes]
	}
	return string(text)
}

// readFileFrom returns the contents of filepath from offset to the end.
func readFileFrom(filepath string, offset int64) (string, error) {
	f, err := os.Open(filepath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return "", err
	}
	data, err := io.ReadAll(f)
	return string(data), err
}
