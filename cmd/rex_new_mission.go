package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/mieubrisse/stacktrace"
	"github.com/spf13/cobra"

	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/repo"
	"github.com/odyssey/agenc/internal/rex"
	"github.com/odyssey/agenc/internal/server"
)

// New Mission choices, as the generated agenc.lua passes them back to
// create-mission.
const (
	newMissionChoiceBlank      = "blank"
	newMissionChoiceAdjutant   = "adjutant"
	newMissionChoiceGitHub     = "github"
	newMissionChoiceRepoPrefix = "repo:"
	newMissionChoiceRefPrefix  = "github:"
)

var rexNewMissionItemsCmd = &cobra.Command{
	Use:    newMissionItemsCmdStr,
	Short:  "Print the New Mission choices as JSON for Rex's native picker",
	Hidden: true,
	Long: `Prints the New Mission choices as one JSON object for rex.ui.pick:
{"title": "New Mission", "native": true, "items": [{"id", "title", "subtitle"}]}.

The items are Adjutant, a GitHub repo typed by hand, every repo in the library,
and a blank mission. "native" is false, with no items, when you overrode the
newMission palette command, so the caller falls back to running your command.

This command is called by the agenc.lua that "agenc rex inject" writes; it is
not meant to be run by hand.`,
	Args: cobra.NoArgs,
	RunE: runRexNewMissionItems,
}

var rexCreateMissionCmd = &cobra.Command{
	Use:    createMissionCmdStr + " -- <choice>",
	Short:  "Create the mission chosen in Rex's New Mission picker",
	Hidden: true,
	Long: `Creates the mission for one New Mission choice: blank, adjutant,
repo:<library repo name> or github:<repo reference>. A reference is resolved
(and cloned into the library if needed) first. The calling block, from --block,
is where the new mission's window is placed.

On success it prints the new mission's Rex location (session and window) as one
line of JSON on stdout. A choice that is not valid fails with one line on
stderr and exit status 1.

This command is called by the agenc.lua that "agenc rex inject" writes; it is
not meant to be run by hand.`,
	Args: cobra.ExactArgs(1),
	RunE: runRexCreateMission,
}

var (
	rexNewMissionBlock   string
	rexNewMissionSession string
)

func init() {
	for _, c := range []*cobra.Command{rexNewMissionItemsCmd, rexCreateMissionCmd} {
		c.Flags().StringVar(&rexNewMissionBlock, rexBlockFlagName, "", "the calling Rex block (block:<uuid>)")
		// The generated agenc.lua sends the same caller flags to every rex
		// subcommand.
		c.Flags().StringVar(&rexNewMissionSession, rexSessionFlagName, "", "the calling Rex session (accepted, unused)")
		rexCmd.AddCommand(c)
	}
}

// rexReferenceResolveTimeout bounds how long create-mission waits for a
// github:<ref> choice to resolve (and clone). The generated agenc.lua waits 25 s
// for create-mission and then says the mission is still starting, which would be
// false while no mission has been requested yet, so this fails first.
const rexReferenceResolveTimeout = 20 * time.Second

// rexNewMission is the native New Mission picker's back end, with its
// collaborators injectable.
type rexNewMission struct {
	agencDirpath string
	// listRepos returns the library's repo names.
	listRepos func() []string
	// resolveReference turns a repo reference into a library repo name,
	// giving up when ctx is done.
	resolveReference func(ctx context.Context, input string) (string, error)
	// resolveTimeout bounds resolveReference; see rexReferenceResolveTimeout.
	resolveTimeout time.Duration
	create         func(server.CreateMissionRequest) (*server.MissionResponse, error)
	stdout         io.Writer
}

func newRexNewMission() rexNewMission {
	agencDirpath, _ := config.GetAgencDirpath()
	return rexNewMission{
		agencDirpath: agencDirpath,
		listRepos: func() []string {
			var names []string
			for _, entry := range listRepoLibrary(agencDirpath) {
				names = append(names, entry.RepoName)
			}
			return names
		},
		resolveReference: func(ctx context.Context, input string) (string, error) {
			result, err := repo.ResolveAsRepoReference(ctx, agencDirpath, input, repo.GetDefaultGitHubUser())
			if err != nil {
				return "", err
			}
			return result.RepoName, nil
		},
		resolveTimeout: rexReferenceResolveTimeout,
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

func runRexNewMissionItems(cmd *cobra.Command, args []string) error {
	out, err := newRexNewMission().renderItems()
	if err != nil {
		failRexAction(err)
	}
	if _, err := os.Stdout.Write(out); err != nil {
		failRexAction(err)
	}
	return nil
}

func runRexCreateMission(cmd *cobra.Command, args []string) error {
	if err := newRexNewMission().createMission(args[0], rexNewMissionBlock); err != nil {
		failRexAction(err)
	}
	return nil
}

type rexNewMissionItems struct {
	Title  string           `json:"title"`
	Native bool             `json:"native"`
	Items  []rexPaletteItem `json:"items"`
}

// isNative reports whether newMission still runs its default floating layer,
// which is what the native picker replaces. An overridden newMission must keep
// running the user's own command.
func (n rexNewMission) isNative() (bool, error) {
	return isNativeLayerCommand("newMission")
}

// isNativeLayerCommand reports whether the builtin palette command name still
// runs its default floating layer, which a native picker replaces. A command
// the user overrode must keep running their own command.
func isNativeLayerCommand(name string) (bool, error) {
	entry, err := findRexPaletteCommand(name)
	if err != nil {
		return false, err
	}
	plan := rex.PlanFor(entry)
	def := rex.PlanFor(config.ResolvedPaletteCommand{
		Name:      entry.Name,
		Command:   *config.BuiltinPaletteCommands[entry.Name].Command,
		IsBuiltin: true,
	})
	return plan.Kind == rex.PlanLayer && plan.Kind == def.Kind && strings.Join(plan.Argv, " ") == strings.Join(def.Argv, " "), nil
}

// renderItems builds the items JSON. Repo titles match the fzf New Mission
// list's text but come from formatRepoDisplay, never a ...ForPicker helper, so
// they are plain text; encoding/json escapes anything else, so the output holds
// no raw escape byte.
func (n rexNewMission) renderItems() ([]byte, error) {
	native, err := n.isNative()
	if err != nil {
		return nil, err
	}
	result := rexNewMissionItems{Title: "New Mission", Native: native, Items: []rexPaletteItem{}}
	if native {
		result.Items = append(result.Items,
			rexPaletteItem{ID: newMissionChoiceAdjutant, Title: "Adjutant"},
			rexPaletteItem{ID: newMissionChoiceGitHub, Title: "Github Repo", Subtitle: "Type a repo reference"},
		)
		// A config that does not read leaves titles as plain repo names;
		// isNative above has already surfaced a broken config.
		cfg, _, _ := config.ReadAgencConfig(n.agencDirpath)
		for _, name := range n.listRepos() {
			title := withDefaultRepoIcon(formatRepoDisplay(name, false, cfg), name, cfg)
			result.Items = append(result.Items, rexPaletteItem{ID: newMissionChoiceRepoPrefix + name, Title: title})
		}
		result.Items = append(result.Items, rexPaletteItem{ID: newMissionChoiceBlank, Title: "Blank Mission"})
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(result); err != nil {
		return nil, stacktrace.Propagate(err, "failed to encode the New Mission items")
	}
	return buf.Bytes(), nil
}

// specFor maps a picker choice to the mission to create. The errors are
// sentences for a person, shown by Rex as is.
func (n rexNewMission) specFor(choice string) (rex.CreateSpec, error) {
	switch {
	case choice == newMissionChoiceBlank:
		return rex.CreateSpec{}, nil
	case choice == newMissionChoiceAdjutant:
		return rex.CreateSpec{Adjutant: true}, nil
	case strings.HasPrefix(choice, newMissionChoiceRepoPrefix):
		return rex.CreateSpec{Repo: strings.TrimPrefix(choice, newMissionChoiceRepoPrefix)}, nil
	case strings.HasPrefix(choice, newMissionChoiceRefPrefix):
		input := strings.TrimSpace(strings.TrimPrefix(choice, newMissionChoiceRefPrefix))
		if input == "" || !repo.LooksLikeRepoReference(input) {
			return rex.CreateSpec{}, fmt.Errorf("Not a valid repo reference: %s", input) //nolint:staticcheck // ST1005: user-facing message, shown verbatim
		}
		name, err := n.resolveWithinTimeout(input)
		if err != nil {
			return rex.CreateSpec{}, err
		}
		return rex.CreateSpec{Repo: name}, nil
	}
	return rex.CreateSpec{}, fmt.Errorf("Unknown New Mission choice: %s", choice) //nolint:staticcheck // ST1005: user-facing message, shown verbatim
}

// resolveWithinTimeout runs resolveReference under a context that expires
// after n.resolveTimeout. Expiry stops any git clone the resolve started (see
// mission.EnsureRepoClone), so nothing outlives this command and no partial
// clone is left at the library path.
func (n rexNewMission) resolveWithinTimeout(input string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), n.resolveTimeout)
	defer cancel()
	name, err := n.resolveReference(ctx, input)
	if err != nil {
		// The resolve's errors do not all wrap ctx's (stacktrace has no
		// Unwrap), so ctx itself says whether the time ran out.
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("Fetching %s took too long; try again.", input) //nolint:staticcheck // ST1005: user-facing message, shown verbatim
		}
		return "", err
	}
	return name, nil
}

// createMission creates the mission for choice on behalf of the caller in
// block and prints where its window landed.
func (n rexNewMission) createMission(choice, block string) error {
	spec, err := n.specFor(choice)
	if err != nil {
		return err
	}
	loc, err := rexCreateMission(n.create, spec, block)
	if err != nil {
		return err
	}
	return writeRexMissionLocation(n.stdout, loc)
}
