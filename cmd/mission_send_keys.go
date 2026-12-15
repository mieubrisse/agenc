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
  echo "fix the bug" | agenc mission send-keys abc123 - Enter

Stdin is read only when no keys are given or at a key that is exactly "-",
where the piped text takes that key's place. A literal "-" therefore cannot be
typed as a key.`,
	Args: cobra.MinimumNArgs(1),
	RunE: runMissionSendKeys,
}

func init() {
	missionCmd.AddCommand(missionSendKeysCmd)
}

// maxSendKeysStdinBytes caps how much stdin send-keys will read.
const maxSendKeysStdinBytes = 1 << 20 // 1 MiB

// stdinKeyMarker is the key that stands for "the text on stdin".
const stdinKeyMarker = "-"

// resolveSendKeys builds the key list. Stdin is read only when no keys are
// given (and stdin is not a terminal) or at a key that is exactly "-", whose
// position the stdin text takes. A caller that passes keys and no "-" never
// touches stdin, so a pipe that never closes cannot hang it.
func resolveSendKeys(positionalKeys []string, stdin io.Reader, stdinIsTerminal bool) ([]string, error) {
	dashCount := 0
	for _, key := range positionalKeys {
		if key == stdinKeyMarker {
			dashCount++
		}
	}
	if dashCount > 1 {
		return nil, stacktrace.NewError("%q reads stdin and may appear only once, but more than one was given", stdinKeyMarker)
	}
	if dashCount == 0 && len(positionalKeys) > 0 {
		return positionalKeys, nil
	}
	if stdinIsTerminal {
		if dashCount == 1 {
			return nil, stacktrace.NewError("%q reads keys from stdin, but stdin is a terminal", stdinKeyMarker)
		}
		return nil, nil
	}

	data, err := io.ReadAll(io.LimitReader(stdin, maxSendKeysStdinBytes+1))
	if err != nil {
		return nil, stacktrace.Propagate(err, "failed to read stdin")
	}
	if len(data) > maxSendKeysStdinBytes {
		return nil, stacktrace.NewError("stdin exceeds maximum size of %d bytes", maxSendKeysStdinBytes)
	}
	stdinContent := strings.TrimRight(string(data), "\n")

	keys := make([]string, 0, len(positionalKeys)+1)
	if dashCount == 0 {
		if stdinContent != "" {
			keys = append(keys, stdinContent)
		}
		return keys, nil
	}
	for _, key := range positionalKeys {
		if key != stdinKeyMarker {
			keys = append(keys, key)
		} else if stdinContent != "" {
			keys = append(keys, stdinContent)
		}
	}
	return keys, nil
}

func runMissionSendKeys(cmd *cobra.Command, args []string) error {
	missionIDInput := args[0]
	positionalKeys := args[1:]

	stdinIsTerminal := isatty.IsTerminal(os.Stdin.Fd()) || isatty.IsCygwinTerminal(os.Stdin.Fd())
	keys, err := resolveSendKeys(positionalKeys, os.Stdin, stdinIsTerminal)
	if err != nil {
		return err
	}

	if len(keys) == 0 {
		return stacktrace.NewError(
			"no keys provided — pass keys as arguments or pipe via stdin\n\n"+
				"Examples:\n"+
				"  %s %s %s abc123 \"hello world\" Enter\n"+
				"  echo \"hello\" | %s %s %s abc123\n"+
				"  echo \"hello\" | %s %s %s abc123 - Enter",
			agencCmdStr, missionCmdStr, sendKeysCmdStr,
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
