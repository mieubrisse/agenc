package cmd

import (
	"bufio"
	"fmt"
	"io"
	"log/slog"
	"os"

	"github.com/mieubrisse/stacktrace"
	"github.com/spf13/cobra"

	"github.com/odyssey/agenc/internal/claudeconfig"
	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/server"
	"github.com/odyssey/agenc/internal/wrapper"
)

var runWrapperFlag bool
var resumePromptFlag string
var unattendedFlag bool

// unattendedFlagName is the server's name for the flag, which it emits in the
// wrapper resume command, so the two cannot drift.
const unattendedFlagName = server.UnattendedFlagName

var missionResumeCmd = &cobra.Command{
	Use:    resumeCmdStr + " [mission-id]",
	Short:  "Internal: run the wrapper process directly",
	Hidden: true,
	Args:   cobra.ArbitraryArgs,
	RunE:   runMissionResume,
}

func init() {
	missionCmd.AddCommand(missionResumeCmd)
	missionResumeCmd.Flags().BoolVar(&runWrapperFlag, runWrapperFlagName, false, "run the wrapper process directly (internal use)")
	missionResumeCmd.Flags().StringVar(&resumePromptFlag, promptFlagName, "", "initial prompt (internal use)")
	missionResumeCmd.Flags().BoolVar(&unattendedFlag, unattendedFlagName, false, "nobody watches this window: on a startup failure, log and exit without waiting for Enter (internal use)")
	missionResumeCmd.Flags().MarkHidden(runWrapperFlagName)
	missionResumeCmd.Flags().MarkHidden(promptFlagName)
	missionResumeCmd.Flags().MarkHidden(unattendedFlagName)
}

func runMissionResume(cmd *cobra.Command, args []string) error {
	if runWrapperFlag {
		if len(args) != 1 {
			return stacktrace.NewError("--run-wrapper requires exactly one mission ID argument")
		}
		return runWrapperDirect(args[0], resumePromptFlag, unattendedFlag)
	}

	// Interactive resume has been folded into "mission attach".
	return stacktrace.NewError("use 'agenc mission attach' instead; 'mission resume' is now internal-only (--run-wrapper)")
}

// runWrapperDirect runs the wrapper process directly in the current process.
// This is the code path used by tmux pool windows to actually start the
// wrapper that manages the Claude child process. The missionID must be a
// full UUID. The initialPrompt is optional; if non-empty, it is passed to
// Claude when starting a new conversation.
//
// On error, the error is appended to the mission's wrapper.log and printed.
// An attended mission then pauses with a "Press Enter" prompt so the user can
// read it before the pane closes. An unattended one (started with
// --unattended, which the server passes for headless and cron spawns, or whose
// source is cron) exits at once: nobody will press Enter, and waiting would
// leave the window hanging forever.
func runWrapperDirect(missionID string, initialPrompt string, unattended bool) error {
	return runWrapperDirectWith(missionID, initialPrompt, unattended, doRunWrapperDirect, os.Stdin, os.Stderr)
}

// runWrapperDirectWith is runWrapperDirect with the wrapper run and the
// terminal injected, so tests can prove an unattended failure never reads
// stdin. run returns the mission's source ("" when unknown) with its error.
func runWrapperDirectWith(missionID, initialPrompt string, unattended bool, run func(missionID, initialPrompt string) (missionSource string, err error), stdin io.Reader, stderr io.Writer) error {
	source, err := run(missionID, initialPrompt)
	if err == nil {
		return nil
	}
	logWrapperFailure(missionID, err, stderr)
	if unattended || source == server.CronMissionSource {
		fmt.Fprintf(stderr, "\nWrapper failed: %v\n", err)
		return err
	}
	fmt.Fprintf(stderr, "\nWrapper failed: %v\n\nPress Enter to close this window.\n", err)
	_, _ = bufio.NewReader(stdin).ReadBytes('\n') // intentionally ignored: press-enter-to-continue prompt
	return err
}

// logWrapperFailure appends err to the mission's wrapper.log as a JSON line,
// the format of the wrapper's own log, so the failure outlives the pane. It
// does not create the mission directory: a mission that has none is not one
// whose log anyone will read. A failure to write is reported on stderr.
func logWrapperFailure(missionID string, runErr error, stderr io.Writer) {
	agencDirpath, err := config.GetAgencDirpath()
	if err != nil {
		fmt.Fprintf(stderr, "could not record the failure in wrapper.log: %v\n", err)
		return
	}
	logFilepath := config.GetMissionWrapperLogFilepath(agencDirpath, missionID)
	f, err := os.OpenFile(logFilepath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0644)
	if err != nil {
		fmt.Fprintf(stderr, "could not record the failure in wrapper.log: %v\n", err)
		return
	}
	defer f.Close()
	slog.New(slog.NewJSONHandler(f, nil)).Error("Wrapper failed to start", "error", runErr.Error())
}

// doRunWrapperDirect runs the wrapper and returns the mission's source, or ""
// when the mission record was never read or has none.
func doRunWrapperDirect(missionID string, initialPrompt string) (missionSource string, err error) {
	agencDirpath, err := config.GetAgencDirpath()
	if err != nil {
		return "", stacktrace.Propagate(err, "failed to resolve agenc directory")
	}

	client, err := serverClient()
	if err != nil {
		return "", err
	}

	missionRecord, err := client.GetMission(missionID)
	if err != nil {
		return "", stacktrace.Propagate(err, "failed to get mission")
	}
	if missionRecord.Source != nil {
		missionSource = *missionRecord.Source
	}

	// Propagate the mission source into the spawned Claude process's
	// environment so hooks (e.g. yappblocker-gate.sh) can distinguish
	// cron-spawned missions from interactive ones. The wrapper's
	// BuildClaudeCmd appends os.Environ() onto the Claude command, so
	// anything set here inherits automatically.
	if missionRecord.Source != nil {
		if err := os.Setenv(config.MissionSourceEnvVar, *missionRecord.Source); err != nil {
			return missionSource, stacktrace.Propagate(err, "failed to set %s env var", config.MissionSourceEnvVar)
		}
	}
	if missionRecord.SourceMetadata != nil {
		if err := os.Setenv(config.MissionSourceMetadataEnvVar, *missionRecord.SourceMetadata); err != nil {
			return missionSource, stacktrace.Propagate(err, "failed to set %s env var", config.MissionSourceMetadataEnvVar)
		}
	}

	// Check if the wrapper is already running for this mission
	pidFilepath := config.GetMissionPIDFilepath(agencDirpath, missionID)
	pid, err := server.ReadPID(pidFilepath)
	if err == nil && server.IsProcessRunning(pid) {
		return missionSource, stacktrace.NewError("mission '%s' is already running (wrapper PID %d)", missionID, pid)
	}

	// Check for old-format mission (no agent/ subdirectory)
	agentDirpath := config.GetMissionAgentDirpath(agencDirpath, missionID)
	if _, err := os.Stat(agentDirpath); os.IsNotExist(err) {
		return missionSource, stacktrace.NewError(
			"mission '%s' uses the old directory format (no agent/ subdirectory); "+
				"please archive it with '%s %s %s %s' and create a new mission",
			missionID, agencCmdStr, missionCmdStr, archiveCmdStr, missionID,
		)
	}

	// Determine if this is a resume (existing conversation) or a fresh start
	hasConversation := claudeconfig.GetLastSessionID(agencDirpath, missionID) != ""

	w, err := wrapper.NewWrapper(
		agencDirpath,
		missionID,
		missionRecord.GitRepo,
		initialPrompt,
		missionRecord.ClaudePassthroughArgs,
		missionRecord.ClaudeEnv,
	)
	if err != nil {
		return missionSource, stacktrace.Propagate(err, "failed to set up the wrapper for mission '%v'", missionID)
	}
	return missionSource, w.Run(hasConversation)
}
