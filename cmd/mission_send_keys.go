package cmd

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/mattn/go-isatty"
	"github.com/mieubrisse/stacktrace"
	"github.com/spf13/cobra"

	"github.com/odyssey/agenc/internal/database"
)

var missionSendKeysCmd = &cobra.Command{
	Use:   sendKeysCmdStr + " <mission-id> [keys...]",
	Short: "Send keystrokes to a running mission's terminal pane",
	Long: `Send keystrokes to a running mission's terminal pane (tmux or Rex).

Use tmux key names for special keys, under either backend. Names are matched
case-insensitively:
  Enter, Escape, Tab, BTab, BSpace, Space, Up, Down, Left, Right, Home, End,
  IC/Insert, DC/Delete, PPage/PageUp/PgUp, NPage/PageDown/PgDn, F1-F12,
  KP0-KP9, KPEnter, KP/, KP*, KP-, KP+, KP.
Modifiers C-, M- and S- combine in any order (C-c, M-x, C-Left, C-M-x), and ^x
means C-x. Any other argument, including words such as C-style or KPI, is
typed as text.

Under tmux the keys go to tmux verbatim. Under Rex each name is translated to
the bytes tmux would send, so C-m is Enter and C-i is Tab. A key name that
Rex cannot send (for example C-', C-., S-a or F13) is refused before anything
is sent.

Examples:
  agenc mission send-keys abc123 "hello world" Enter
  agenc mission send-keys abc123 C-c
  echo "fix the bug" | agenc mission send-keys abc123
  echo "fix the bug" | agenc mission send-keys abc123 Enter`,
	Args: cobra.MinimumNArgs(1),
	RunE: runMissionSendKeys,
}

func init() {
	missionCmd.AddCommand(missionSendKeysCmd)
}

func runMissionSendKeys(cmd *cobra.Command, args []string) error {
	missionIDInput := args[0]
	positionalKeys := args[1:]

	// Build the keys list: stdin content first (if piped), then positional args
	var keys []string

	if !isatty.IsTerminal(os.Stdin.Fd()) && !isatty.IsCygwinTerminal(os.Stdin.Fd()) {
		const maxStdinBytes = 1 << 20 // 1 MiB
		data, err := io.ReadAll(io.LimitReader(os.Stdin, maxStdinBytes+1))
		if err != nil {
			return stacktrace.Propagate(err, "failed to read stdin")
		}
		if len(data) > maxStdinBytes {
			return stacktrace.NewError("stdin exceeds maximum size of %d bytes", maxStdinBytes)
		}
		stdinContent := strings.TrimRight(string(data), "\n")
		if stdinContent != "" {
			keys = append(keys, stdinContent)
		}
	}

	keys = append(keys, positionalKeys...)

	if len(keys) == 0 {
		return stacktrace.NewError(
			"no keys provided — pass keys as arguments or pipe via stdin\n\n"+
				"Examples:\n"+
				"  %s %s %s abc123 \"hello world\" Enter\n"+
				"  echo \"hello\" | %s %s %s abc123",
			agencCmdStr, missionCmdStr, sendKeysCmdStr,
			agencCmdStr, missionCmdStr, sendKeysCmdStr,
		)
	}

	client, err := serverClient()
	if err != nil {
		return err
	}

	// Resolve mission ID (supports short IDs)
	missionID, err := client.ResolveMissionID(missionIDInput)
	if err != nil {
		return stacktrace.Propagate(err, "failed to resolve mission ID")
	}

	if err := client.SendKeys(missionID, keys); err != nil {
		return stacktrace.Propagate(err, "failed to send keys to mission %s", database.ShortID(missionID))
	}

	fmt.Printf("Sent %d key(s) to mission %s\n", len(keys), database.ShortID(missionID))
	return nil
}
