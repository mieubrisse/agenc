package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/mieubrisse/stacktrace"
	"github.com/spf13/cobra"

	"github.com/odyssey/agenc/internal/claudebin"
	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/database"
	"github.com/odyssey/agenc/internal/server"
	"github.com/odyssey/agenc/internal/version"
)

var doctorCmd = &cobra.Command{
	Use:   doctorCmdStr,
	Short: "Report how the server finds claude, and check configuration",
	Long: `Report the facts needed to tell why a mission cannot find or run claude, as
the AgenC server sees them, then run a few local configuration checks.

Sections:
  AgenC CLI     the CLI's version
  AgenC server  the server's version (flagged when it differs from the CLI's),
                its effective shellPathMode, and where its PATH came from
  PATH          the server's PATH, one entry per line
  claude        where claude resolves, from which source (env, config, PATH
                or fallback), and what claude reports as its version (5-second limit)
  Checks        one OK or -- line per check

The server does the work; doctor never starts it. When the server is not
running or does not answer, doctor says so and shows how claude resolves from
this shell instead, which may differ from what the server would find.

Exits 1 when the server is unreachable, claude does not resolve or does not
run, or the server's version differs from the CLI's. The local configuration
checks that follow are advisory and do not change the exit code.`,
	Args: cobra.NoArgs,
	RunE: runDoctor,
}

func init() {
	rootCmd.AddCommand(doctorCmd)
}

// errDoctorFoundProblems is what runDoctor returns when a check failed, so
// the process exits 1. The report itself has already said what failed.
var errDoctorFoundProblems = errors.New("doctor found problems; see the checks above")

// checkResult represents the outcome of a single doctor check.
type checkResult struct {
	name    string
	passed  bool
	message string // shown when the check does not pass
}

func runDoctor(cmd *cobra.Command, args []string) error {
	agencDirpath, err := config.GetAgencDirpath()
	if err != nil {
		return stacktrace.Propagate(err, "failed to get agenc directory path")
	}

	state := fetchDoctorReport(agencDirpath)
	var local doctorLocalView
	if state.report == nil {
		local = localDoctorView(agencDirpath)
	}
	failed := renderDoctorReport(os.Stdout, version.Version, state, local)

	fmt.Println()
	fmt.Println("Local configuration (advisory; does not change the exit code)")
	printLocalChecks([]checkResult{
		checkTmuxKeybindingsInjected(),
		checkOAuthTokenPermissions(),
		checkWrapperSocketPermissions(),
		checkNoClaudeModificationsOverlay(),
	})

	if failed {
		return errDoctorFoundProblems
	}
	return nil
}

// doctorServerState is what doctor learned from the server. report is set
// when GET /doctor answered. Otherwise err says why not, in one line, and
// health is set when the server is running but predates GET /doctor.
type doctorServerState struct {
	report *server.DoctorResponse
	health *server.HealthResponse
	err    error
}

// fetchDoctorReport asks the running server for GET /doctor. It does not
// start a server: doctor reports on the server that is running, and one it
// started from this shell would inherit this shell's PATH and hide the
// problem being diagnosed.
func fetchDoctorReport(agencDirpath string) doctorServerState {
	if !server.IsRunning(config.GetServerPIDFilepath(agencDirpath)) {
		return doctorServerState{err: errors.New("the AgenC server is not running")}
	}
	return queryDoctor(server.NewClient(config.GetServerSocketFilepath(agencDirpath)))
}

// queryDoctor calls GET /doctor. A 404 means a server older than the CLI,
// which has no such route; GET /health, as checkServerVersion uses, then
// gives its version so the report can say to restart it. Errors are cut to
// their first line: the client's carry a stack trace on the lines after.
func queryDoctor(client *server.Client) doctorServerState {
	resp, err := client.GetDoctor()
	if err == nil {
		return doctorServerState{report: resp}
	}
	if server.IsNotFound(err) {
		if health, herr := client.GetHealth(); herr == nil {
			return doctorServerState{health: health, err: errors.New("the AgenC server has no doctor endpoint; it predates this CLI")}
		}
	}
	return doctorServerState{err: fmt.Errorf("the AgenC server did not answer: %s", firstLineOf(err.Error()))}
}

// doctorLocalView is the CLI's own view, shown only when the server cannot
// be asked: this shell's PATH and where claude resolves from it.
type doctorLocalView struct {
	Path   string
	Claude server.DoctorClaude
}

// localDoctorView resolves claude from this shell, with config's claudeBinary.
func localDoctorView(agencDirpath string) doctorLocalView {
	view := doctorLocalView{Path: os.Getenv("PATH")}
	cfg, _, err := config.ReadAgencConfig(agencDirpath)
	if err != nil {
		view.Claude.Error = "config.yml could not be read: " + err.Error()
		return view
	}
	r, err := claudebin.Resolve(cfg.ClaudeBinary)
	if err != nil {
		view.Claude.Error = err.Error()
		return view
	}
	view.Claude.Path = r.Path
	view.Claude.Source = r.Source
	return view
}

// renderDoctorReport writes the report as plain text, with no ANSI escapes,
// and returns whether any check failed. When state has no report, local is
// what is shown in place of the server's view.
func renderDoctorReport(w io.Writer, cliVersion string, state doctorServerState, local doctorLocalView) bool {
	fmt.Fprintln(w, "AgenC CLI")
	fmt.Fprintf(w, "  version: %s\n", cliVersion)
	fmt.Fprintln(w)

	resp := state.report
	if resp == nil {
		fmt.Fprintln(w, "AgenC server")
		var checks []server.DoctorCheck
		if state.health != nil {
			// Running, but too old to answer: say to restart, not to start.
			checks = append(checks, outdatedServerVersionCheck(w, state.health.Version, cliVersion, state.err))
			fmt.Fprintf(w, "  Restart it with '%s %s %s' and run '%s %s' again. Until then, what follows is\n",
				agencCmdStr, serverCmdStr, restartCmdStr, agencCmdStr, doctorCmdStr)
		} else {
			fmt.Fprintf(w, "  not reachable: %s\n", firstLineOf(state.err.Error()))
			checks = append(checks, server.DoctorCheck{Name: "server reachable", Detail: state.err.Error()})
			fmt.Fprintf(w, "  Start it with '%s %s %s' and run '%s %s' again. Until then, what follows is\n",
				agencCmdStr, serverCmdStr, startCmdStr, agencCmdStr, doctorCmdStr)
		}
		fmt.Fprintln(w, "  this shell's own view, which may differ from what the server would find.")
		fmt.Fprintln(w)
		writeDoctorPATH(w, "PATH (this shell)", local.Path)
		writeDoctorClaude(w, "claude (as this shell resolves it)", local.Claude, false)
		if local.Claude.Error != "" {
			checks = append(checks, server.DoctorCheck{Name: "claude resolves (this shell)", Detail: firstLineOf(local.Claude.Error)})
		} else {
			checks = append(checks, server.DoctorCheck{Name: "claude resolves (this shell)", OK: true,
				Detail: fmt.Sprintf("%s (from %s)", local.Claude.Path, local.Claude.Source)})
		}
		return writeDoctorChecks(w, checks)
	}

	fmt.Fprintln(w, "AgenC server")
	versionCheck := server.DoctorCheck{Name: "server version matches CLI", OK: true, Detail: resp.ServerVersion}
	if warning := serverVersionWarning(resp.ServerVersion, cliVersion); warning != "" {
		versionCheck.OK = false
		versionCheck.Detail = strings.TrimSpace(strings.TrimPrefix(warning, "⚠"))
		fmt.Fprintf(w, "  version: %s  (differs from the CLI's %s)\n", resp.ServerVersion, cliVersion)
	} else {
		fmt.Fprintf(w, "  version: %s\n", resp.ServerVersion)
	}
	fmt.Fprintf(w, "  shellPathMode: %s\n", resp.ShellPathMode)
	fmt.Fprintf(w, "  PATH source: %s\n", resp.PathSource)
	fmt.Fprintln(w)
	writeDoctorPATH(w, "PATH", resp.Path)
	writeDoctorClaude(w, "claude", resp.Claude, true)
	return writeDoctorChecks(w, append(append([]server.DoctorCheck{}, resp.Checks...), versionCheck))
}

// outdatedServerVersionCheck prints the version line of a server that is
// running but has no GET /doctor, and returns its failed version check. The
// check fails even when the versions match: such a server is a build from
// before doctor whose version string did not change.
func outdatedServerVersionCheck(w io.Writer, serverVersion, cliVersion string, why error) server.DoctorCheck {
	check := server.DoctorCheck{Name: "server version matches CLI"}
	if warning := serverVersionWarning(serverVersion, cliVersion); warning != "" {
		fmt.Fprintf(w, "  version: %s  (differs from the CLI's %s)\n", serverVersion, cliVersion)
		check.Detail = strings.TrimSpace(strings.TrimPrefix(warning, "⚠"))
	} else {
		fmt.Fprintf(w, "  version: %s\n", serverVersion)
		check.Detail = fmt.Sprintf("%s. Run '%s %s %s' to upgrade.", why, agencCmdStr, serverCmdStr, restartCmdStr)
	}
	fmt.Fprintf(w, "  %s\n", why)
	return check
}

// writeDoctorPATH prints a PATH one entry per line under title.
func writeDoctorPATH(w io.Writer, title, path string) {
	fmt.Fprintln(w, title)
	if path == "" {
		fmt.Fprintln(w, "  (empty)")
	}
	for _, entry := range strings.Split(path, ":") {
		if entry != "" {
			fmt.Fprintf(w, "  %s\n", entry)
		}
	}
	fmt.Fprintln(w)
}

// writeDoctorClaude prints where claude resolves and, when it does not, the
// full error, whose later lines say how to fix it.
func writeDoctorClaude(w io.Writer, title string, c server.DoctorClaude, withVersion bool) {
	fmt.Fprintln(w, title)
	if c.Path != "" {
		fmt.Fprintf(w, "  path: %s\n", c.Path)
		fmt.Fprintf(w, "  source: %s\n", c.Source)
	}
	if withVersion && c.Version != "" {
		fmt.Fprintf(w, "  version: %s\n", c.Version)
	}
	if c.Error != "" {
		fmt.Fprintln(w, "  error:")
		for _, line := range strings.Split(c.Error, "\n") {
			fmt.Fprintf(w, "    %s\n", line)
		}
	}
	fmt.Fprintln(w)
}

// writeDoctorChecks prints one line per check and returns whether any failed.
func writeDoctorChecks(w io.Writer, checks []server.DoctorCheck) bool {
	fmt.Fprintln(w, "Checks")
	failed := false
	for _, c := range checks {
		marker := "OK"
		if !c.OK {
			marker = "--"
			failed = true
		}
		// One line per check: the full text, if any, is shown elsewhere.
		fmt.Fprintf(w, "  %s  %s: %s\n", marker, c.Name, firstLineOf(c.Detail))
	}
	return failed
}

// firstLineOf returns s up to its first newline.
func firstLineOf(s string) string {
	return strings.SplitN(s, "\n", 2)[0]
}

// printLocalChecks prints the CLI-side configuration checks.
func printLocalChecks(checks []checkResult) {
	for _, check := range checks {
		if check.passed {
			fmt.Printf("  OK  %s\n", check.name)
		} else {
			fmt.Printf("  --  %s\n", check.name)
			fmt.Printf("      %s\n", check.message)
		}
	}
}

// checkTmuxKeybindingsInjected verifies that the user's tmux.conf contains
// the AgenC keybindings sentinel block.
func checkTmuxKeybindingsInjected() checkResult {
	name := "tmux keybindings injected"

	tmuxConfFilepath, exists, err := findTmuxConfFilepath()
	if err != nil {
		return checkResult{
			name:    name,
			passed:  false,
			message: fmt.Sprintf("could not locate tmux.conf: %v", err),
		}
	}

	if !exists {
		return checkResult{
			name:    name,
			passed:  false,
			message: fmt.Sprintf("no tmux.conf found; run '%s %s %s' to install keybindings", agencCmdStr, tmuxCmdStr, injectCmdStr),
		}
	}

	content, err := os.ReadFile(tmuxConfFilepath)
	if err != nil {
		return checkResult{
			name:    name,
			passed:  false,
			message: fmt.Sprintf("could not read %s: %v", tmuxConfFilepath, err),
		}
	}

	if strings.Contains(string(content), sentinelBegin) {
		return checkResult{name: name, passed: true}
	}

	return checkResult{
		name:    name,
		passed:  false,
		message: fmt.Sprintf("run '%s %s %s' to install keybindings", agencCmdStr, tmuxCmdStr, injectCmdStr),
	}
}

// checkOAuthTokenPermissions verifies that the OAuth token file has
// restrictive permissions (mode 0600) to prevent leakage.
//
// Under State Y, an absent token file is normal and expected: AgenC missions
// default to native Claude authentication (set up via 'claude auth login').
// The token file is only present when the user has explicitly stored a
// long-lived token via 'agenc token set' as a State-X fallback.
func checkOAuthTokenPermissions() checkResult {
	name := "OAuth token file permissions"

	agencDirpath, err := config.GetAgencDirpath()
	if err != nil {
		return checkResult{
			name:    name,
			passed:  false,
			message: fmt.Sprintf("could not determine agenc directory: %v", err),
		}
	}

	tokenFilepath := config.GetOAuthTokenFilepath(agencDirpath)
	info, err := os.Stat(tokenFilepath)
	if err != nil {
		if os.IsNotExist(err) {
			// No token file is fine under State Y — native Claude auth is the default.
			// Users who need an explicit token can run: agenc token set <token>
			return checkResult{name: name, passed: true}
		}
		return checkResult{
			name:    name,
			passed:  false,
			message: fmt.Sprintf("could not stat %s: %v", tokenFilepath, err),
		}
	}

	mode := info.Mode().Perm()
	if mode != 0600 {
		return checkResult{
			name:    name,
			passed:  false,
			message: fmt.Sprintf("OAuth token file has permissions %o (should be 0600); fix with: chmod 0600 %s", mode, tokenFilepath),
		}
	}

	return checkResult{name: name, passed: true}
}

// checkWrapperSocketPermissions verifies that active wrapper sockets have
// restrictive permissions (mode 0600) to prevent unauthorized control.
func checkWrapperSocketPermissions() checkResult {
	name := "wrapper socket permissions"

	agencDirpath, err := config.GetAgencDirpath()
	if err != nil {
		return checkResult{
			name:    name,
			passed:  false,
			message: fmt.Sprintf("could not determine agenc directory: %v", err),
		}
	}

	dbFilepath := config.GetDatabaseFilepath(agencDirpath)
	db, err := database.Open(dbFilepath)
	if err != nil {
		return checkResult{
			name:    name,
			passed:  false,
			message: fmt.Sprintf("could not open database: %v", err),
		}
	}
	defer db.Close()

	missions, err := db.ListMissions(database.ListMissionsParams{IncludeArchived: false})
	if err != nil {
		return checkResult{
			name:    name,
			passed:  false,
			message: fmt.Sprintf("could not list missions: %v", err),
		}
	}

	// Check permissions on all wrapper sockets for active missions
	var badSockets []string
	for _, mission := range missions {
		socketFilepath := config.GetMissionSocketFilepath(agencDirpath, mission.ID)
		info, err := os.Stat(socketFilepath)
		if err != nil {
			if os.IsNotExist(err) {
				// Socket doesn't exist — wrapper not running, which is fine
				continue
			}
			return checkResult{
				name:    name,
				passed:  false,
				message: fmt.Sprintf("could not stat %s: %v", socketFilepath, err),
			}
		}

		mode := info.Mode().Perm()
		if mode != 0600 {
			badSockets = append(badSockets, fmt.Sprintf("%s (%s, mode %o)", mission.ShortID, socketFilepath, mode))
		}
	}

	if len(badSockets) > 0 {
		message := "wrapper sockets have overly permissive permissions (should be 0600):\n"
		for _, socket := range badSockets {
			message += fmt.Sprintf("      %s\n", socket)
		}
		message += "      Fix: restart the affected missions"
		return checkResult{
			name:    name,
			passed:  false,
			message: message,
		}
	}

	return checkResult{name: name, passed: true}
}

// claudeModificationsDirname is the name of the retired config overlay
// directory removed in the State-Y flip. Missions now read ~/.claude natively;
// this directory is inert but may confuse users who keep editing it.
const claudeModificationsDirname = "claude-modifications"

// checkNoClaudeModificationsOverlay warns when a leftover claude-modifications
// overlay directory is found in the user's config repo. The overlay was retired
// in the State-Y flip; any content remaining there has no effect on missions.
func checkNoClaudeModificationsOverlay() checkResult {
	name := "no retired claude-modifications overlay"

	agencDirpath, err := config.GetAgencDirpath()
	if err != nil {
		return checkResult{
			name:    name,
			passed:  false,
			message: fmt.Sprintf("could not determine agenc directory: %v", err),
		}
	}

	overlayDirpath := filepath.Join(config.GetConfigDirpath(agencDirpath), claudeModificationsDirname)
	_, err = os.Stat(overlayDirpath)
	if err != nil {
		if os.IsNotExist(err) {
			return checkResult{name: name, passed: true}
		}
		return checkResult{
			name:    name,
			passed:  false,
			message: fmt.Sprintf("could not stat %s: %v", overlayDirpath, err),
		}
	}

	return checkResult{
		name:   name,
		passed: false,
		message: fmt.Sprintf(
			"%s exists but is no longer used.\n"+
				"      Missions now read ~/.claude natively (State Y). "+
				"Any content here has no effect.\n"+
				"      Move content you still want into ~/.claude, then remove the directory:\n"+
				"        rm -rf %s",
			overlayDirpath, overlayDirpath,
		),
	}
}
