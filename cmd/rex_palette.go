package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/mieubrisse/stacktrace"
	"github.com/spf13/cobra"

	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/rex"
)

// Size of the floating layer the fallback palette opens, as fractions of the
// window.
const (
	rexPaletteLayerWidth  = 0.85
	rexPaletteLayerHeight = 0.80
)

var rexPaletteCmd = &cobra.Command{
	Use:    paletteCmdStr,
	Short:  "Open the AgenC palette as an fzf picker in a Rex floating layer",
	Hidden: true,
	Long: `Opens the AgenC command palette as an fzf picker in a floating layer over
--block. The generated agenc.lua runs this when Rex's native picker cannot be
shown (no connected Rex app can show prompts).

The layer runs this same command with --in-layer, which lists the commands
"agenc rex palette-items" lists and runs the chosen one for the calling
--block and --session, not for the layer's own block. Esc or no match closes
the layer silently. A failure, such as fzf missing from PATH, is shown in the
layer, which waits for Enter before closing.

This command is called by the agenc.lua that "agenc rex inject" writes; it is
not meant to be run by hand.`,
	Args: cobra.NoArgs,
	RunE: runRexPalette,
}

var (
	rexPaletteBlock   string
	rexPaletteSession string
	rexPaletteInLayer bool
)

func init() {
	rexPaletteCmd.Flags().StringVar(&rexPaletteBlock, rexBlockFlagName, "", "the calling Rex block (block:<uuid>)")
	rexPaletteCmd.Flags().StringVar(&rexPaletteSession, rexSessionFlagName, "", "the calling Rex session")
	rexPaletteCmd.Flags().BoolVar(&rexPaletteInLayer, inLayerFlagName, false, "run the picker itself; set by the command when it opens its layer")
	rexCmd.AddCommand(rexPaletteCmd)
}

func runRexPalette(cmd *cobra.Command, args []string) error {
	p := newRexPalette()
	var err error
	if rexPaletteInLayer {
		err = p.inLayer(rexPaletteBlock, rexPaletteSession)
	} else {
		err = p.open(rexPaletteBlock, rexPaletteSession)
	}
	if err != nil {
		// inLayer has already printed its message and waited for Enter.
		if !rexPaletteInLayer {
			fmt.Fprintln(os.Stderr, rexActionFailureMessage(err))
		}
		os.Exit(1)
	}
	return nil
}

// errRexPaletteCancelled is what a picker returns when the person backed out.
var errRexPaletteCancelled = errors.New("palette cancelled")

// rexPalette is the fzf fallback palette, with its collaborators injectable.
type rexPalette struct {
	agencDirpath string
	// agencPath is the binary the layer runs: the one running now, as the
	// dispatcher does for its argv.
	agencPath      string
	environ        []string
	runner         rexPlanRunner
	resolveMission func(block string) string
	unread         func() int
	// pick shows entries and returns the chosen command name, or
	// errRexPaletteCancelled.
	pick func(entries []config.ResolvedPaletteCommand, unread int) (string, error)
	// dispatch runs a chosen command for the caller's block and session.
	dispatch     func(name, block, session string) error
	waitForEnter func()
	// stdout is the layer's screen, for the line a create prints first.
	stdout io.Writer
	stderr io.Writer
}

func newRexPalette() rexPalette {
	agencDirpath, _ := config.GetAgencDirpath()
	agencPath, err := os.Executable()
	if err != nil {
		agencPath = ""
	}
	return rexPalette{
		agencDirpath:   agencDirpath,
		agencPath:      agencPath,
		environ:        os.Environ(),
		runner:         rex.NewRunner(),
		resolveMission: resolveMissionUUIDForPane,
		unread:         rexUnreadCount,
		pick:           pickWithFzf,
		dispatch:       rexLayerDispatcher(newRexDispatcher()).dispatch,
		waitForEnter:   waitForEnterOnTerminal,
		stdout:         os.Stdout,
		stderr:         os.Stderr,
	}
}

// rexLayerDispatcher is d for dispatching from the palette's layer. A create
// prints its location JSON for the generated agenc.lua to read, but nothing
// reads the layer's output, so the JSON is discarded rather than shown.
func rexLayerDispatcher(d rexDispatcher) rexDispatcher {
	d.stdout = io.Discard
	return d
}

// open puts the picker in a floating layer over the caller's block. The layer
// is told the caller's block and session, because its own REX_BLOCK is the
// layer's.
func (p rexPalette) open(block, session string) error {
	if block == "" {
		return errRexNeedsTab("palette")
	}
	argv := []string{p.agencPath, rexCmdStr, paletteCmdStr, "--" + rexBlockFlagName, block}
	if session != "" {
		argv = append(argv, "--"+rexSessionFlagName, session)
	}
	argv = append(argv, "--"+inLayerFlagName)
	env := rexDispatchEnv(p.agencDirpath, block, "", environValue(p.environ, "PATH"), environValue(p.environ, "EDITOR"))
	return p.runner.OpenLayer(block, argv, env, rexPaletteLayerWidth, rexPaletteLayerHeight)
}

// inLayer runs inside the layer: pick, then dispatch for the caller. Any
// failure is printed and waited on, because the layer closes with its process
// and nobody could read it otherwise.
func (p rexPalette) inLayer(block, session string) error {
	err := p.pickAndDispatch(block, session)
	if err == nil || errors.Is(err, errRexPaletteCancelled) {
		return nil
	}
	fmt.Fprintln(p.stderr, rexActionFailureMessage(err))
	fmt.Fprintln(p.stderr, "Press Enter to close.")
	p.waitForEnter()
	return err
}

func (p rexPalette) pickAndDispatch(block, session string) error {
	missionUUID := ""
	if block != "" {
		missionUUID = p.resolveMission(block)
	}
	entries, err := rexPaletteEntries(missionUUID)
	if err != nil {
		return err
	}
	name, err := p.pick(entries, p.unread())
	if err != nil {
		return err
	}
	// A create holds the layer open until the server has started the mission;
	// say so, so the wait is not a mystery.
	for _, entry := range entries {
		if entry.Name == name && rex.PlanFor(entry).Kind == rex.PlanCreateMission {
			fmt.Fprintln(p.stdout, "Starting mission…")
			break
		}
	}
	return p.dispatch(name, block, session)
}

// rexKeySuffix is the entry's key as Rex binds it, "ctrl+p", the same text the
// native picker shows as an item's detail; empty when tmux's binding has no Rex
// equivalent (a prefix chord, say).
func rexKeySuffix(entry config.ResolvedPaletteCommand) string {
	if entry.TmuxKeybinding == "" {
		return ""
	}
	key, err := rex.BindingKey(entry.TmuxKeybinding)
	if err != nil {
		return ""
	}
	return key
}

// formatRexPaletteEntryLineForPicker is formatPaletteEntryLineForPicker with
// Rex key names in place of tmux's.
func formatRexPaletteEntryLineForPicker(entry config.ResolvedPaletteCommand) string {
	line := fmt.Sprintf("%s%s%s", ansiBold, stripVariationSelectors(entry.Title), ansiReset)
	if key := rexKeySuffix(entry); key != "" {
		line += fmt.Sprintf(" %s(%s)%s", ansiLightBlue, key, ansiReset)
	}
	if entry.Description != "" {
		line += fmt.Sprintf("\t  %s—  %s%s", ansiDarkGray, entry.Description, ansiReset)
	}
	return line
}

// pickWithFzf lists entries in fzf the way the tmux palette does and returns
// the chosen command's name. Esc, Ctrl-C and no match (exit 130 or 1) cancel.
func pickWithFzf(entries []config.ResolvedPaletteCommand, unread int) (string, error) {
	if _, err := exec.LookPath("fzf"); err != nil {
		return "", errors.New("The palette needs fzf, which is not on the PATH of this Rex layer.") //nolint:staticcheck // ST1005: user-facing message, shown verbatim
	}
	var input strings.Builder
	for _, entry := range entries {
		// The command name is a hidden first field, so the choice maps back
		// by name even when two entries share a title.
		fmt.Fprintf(&input, "%s\t%s\n", entry.Name, formatRexPaletteEntryLineForPicker(entry))
	}
	// Field 1 is the name (hidden), field 2 the title and key, field 3 the
	// description; only the title and key are searched.
	fzfArgs := []string{"--ansi", "--no-multi", "--prompt=  ", "--layout=reverse", "--no-info", "--delimiter", "\t", "--with-nth", "2,3", "--nth", "1"}
	if unread > 0 {
		fzfArgs = append(fzfArgs, "--header="+formatUnreadBannerForPicker(unread))
	}
	fzfCmd := exec.Command("fzf", fzfArgs...)
	fzfCmd.Stdin = strings.NewReader(input.String())
	fzfCmd.Stderr = os.Stderr
	output, err := fzfCmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && (exitErr.ExitCode() == 130 || exitErr.ExitCode() == 1) {
			return "", errRexPaletteCancelled
		}
		return "", stacktrace.Propagate(err, "fzf selection failed")
	}
	selected := strings.TrimRight(string(output), "\r\n")
	name, _, _ := strings.Cut(selected, "\t")
	for _, entry := range entries {
		if entry.Name == name {
			return entry.Name, nil
		}
	}
	return "", fmt.Errorf("unknown palette selection %q", selected)
}

// waitForEnterOnTerminal reads one line from stdin, only when stdin is a
// terminal: with anything else there is no one to wait for.
func waitForEnterOnTerminal() {
	info, err := os.Stdin.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return
	}
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
}
