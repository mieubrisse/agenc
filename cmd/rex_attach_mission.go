package cmd

import (
	"bytes"
	"encoding/json"
	"io"
	"os"

	"github.com/mieubrisse/stacktrace"
	"github.com/spf13/cobra"

	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/database"
	"github.com/odyssey/agenc/internal/server"
)

// rexPickMaxItems is the most items rex.ui.pick accepts (Rex docs,
// customize/custom-ui). The attach list is cut to the newest this many;
// full-text search still reaches the rest.
const rexPickMaxItems = 2000

var rexAttachMissionItemsCmd = &cobra.Command{
	Use:    attachMissionItemsCmdStr,
	Short:  "Print the Attach Mission choices as JSON for Rex's native picker",
	Hidden: true,
	Long: `Prints the missions to attach as one JSON object for rex.ui.pick:
{"native": true, "items": [{"id", "title", "subtitle", "detail"}]}.

Without --query the items are every mission, archived included, most recent
first, as many as rex.ui.pick takes. With --query they are the missions the
"mission attach" picker's search finds for that text, full-text search over
session content included; no match gives an empty items array. Each id is the
mission's full UUID. "native" is false, with no items, when you overrode the
switchMission palette command, so the caller falls back to running your command.

This command is called by the agenc.lua that "agenc rex inject" writes; it is
not meant to be run by hand.`,
	Args: cobra.NoArgs,
	RunE: runRexAttachMissionItems,
}

var rexAttachMissionCmd = &cobra.Command{
	Use:    attachMissionCmdStr + " -- <mission-id>",
	Short:  "Attach the mission chosen in Rex's Attach Mission picker",
	Hidden: true,
	Long: `Attaches a mission to the session of the calling block, from --block,
resuming it first if it is stopped or archived, as "mission attach" does.

On success it prints the mission's Rex location (session and window) as one
line of JSON on stdout. A failure prints the server's message as one line on
stderr and exits with status 1.

This command is called by the agenc.lua that "agenc rex inject" writes; it is
not meant to be run by hand.`,
	Args: cobra.ExactArgs(1),
	RunE: runRexAttachMission,
}

var (
	rexAttachBlock   string
	rexAttachSession string
	rexAttachQuery   string
)

func init() {
	for _, c := range []*cobra.Command{rexAttachMissionItemsCmd, rexAttachMissionCmd} {
		c.Flags().StringVar(&rexAttachBlock, rexBlockFlagName, "", "the calling Rex block (block:<uuid>)")
		// The generated agenc.lua sends the same caller flags to every rex
		// subcommand.
		c.Flags().StringVar(&rexAttachSession, rexSessionFlagName, "", "the calling Rex session (accepted, unused)")
		rexCmd.AddCommand(c)
	}
	rexAttachMissionItemsCmd.Flags().StringVar(&rexAttachQuery, queryFlagName, "", "list only the missions a search for this text finds")
}

// rexAttachMission is the native Attach Mission picker's back end, with its
// collaborators injectable.
type rexAttachMission struct {
	agencDirpath string
	client       missionSearchClient
	// attach attaches the mission into the session of the calling block and
	// returns the server's answer.
	attach func(missionID, block string) (*server.AttachResponse, error)
	stdout io.Writer
}

// lazyMissionSearchClient connects to the server on first use, so building a
// rexAttachMission never starts the server by itself.
type lazyMissionSearchClient struct{}

func (lazyMissionSearchClient) client() (*server.Client, error) { return serverClient() }

func (l lazyMissionSearchClient) GetMission(id string) (*database.Mission, error) {
	c, err := l.client()
	if err != nil {
		return nil, err
	}
	return c.GetMission(id)
}

func (l lazyMissionSearchClient) SearchMissions(query string, limit int) ([]server.SearchMissionsResponse, error) {
	c, err := l.client()
	if err != nil {
		return nil, err
	}
	return c.SearchMissions(query, limit)
}

func (l lazyMissionSearchClient) ListMissions(req server.ListMissionsRequest) ([]*database.Mission, error) {
	c, err := l.client()
	if err != nil {
		return nil, err
	}
	return c.ListMissions(req)
}

func newRexAttachMission() rexAttachMission {
	agencDirpath, _ := config.GetAgencDirpath()
	return rexAttachMission{
		agencDirpath: agencDirpath,
		client:       lazyMissionSearchClient{},
		attach: func(missionID, block string) (*server.AttachResponse, error) {
			client, err := serverClient()
			if err != nil {
				return nil, err
			}
			// The same steps "mission attach" takes for an ID: resolve it,
			// migrate an old marker, then attach on behalf of the caller's
			// pane (under Rex, its block; the server finds the session).
			resolved, err := client.ResolveMissionID(missionID)
			if err != nil {
				return nil, err
			}
			if err := config.MigrateAssistantMarkerIfNeeded(agencDirpath, resolved); err != nil {
				return nil, err
			}
			return client.AttachMissionResponse(resolved, "", block, false)
		},
		stdout: os.Stdout,
	}
}

func runRexAttachMissionItems(cmd *cobra.Command, args []string) error {
	out, err := newRexAttachMission().renderItems(rexAttachQuery)
	if err != nil {
		failRexAction(err)
	}
	if _, err := os.Stdout.Write(out); err != nil {
		failRexAction(err)
	}
	return nil
}

func runRexAttachMission(cmd *cobra.Command, args []string) error {
	if err := newRexAttachMission().attachMission(args[0], rexAttachBlock); err != nil {
		failRexAction(err)
	}
	return nil
}

type rexAttachMissionItems struct {
	Native bool             `json:"native"`
	Items  []rexPaletteItem `json:"items"`
}

// renderItems builds the items JSON: every mission when query is empty, else
// the missions the shared mission search finds for it. All text comes from
// plain formatters, never a ...ForPicker helper, and encoding/json escapes
// anything else, so the output holds no raw escape byte.
func (a rexAttachMission) renderItems(query string) ([]byte, error) {
	native, err := isNativeLayerCommand("switchMission")
	if err != nil {
		return nil, err
	}
	result := rexAttachMissionItems{Native: native, Items: []rexPaletteItem{}}
	if native {
		missions, err := a.missionsFor(query)
		if err != nil {
			return nil, err
		}
		if len(missions) > rexPickMaxItems {
			missions = missions[:rexPickMaxItems]
		}
		// A config that does not read leaves repos as plain names;
		// isNativeLayerCommand above has already surfaced a broken config.
		cfg, _, _ := config.ReadAgencConfig(a.agencDirpath)
		for _, m := range missions {
			result.Items = append(result.Items, rexAttachItem(m, cfg))
		}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(result); err != nil {
		return nil, stacktrace.Propagate(err, "failed to encode the Attach Mission items")
	}
	return buf.Bytes(), nil
}

// missionsFor returns the missions to list, in order: with no query, all of
// them as the fzf attach picker sorts them; with one, the search's matches in
// the search's order.
func (a rexAttachMission) missionsFor(query string) ([]*database.Mission, error) {
	missions, err := a.client.ListMissions(server.ListMissionsRequest{IncludeArchived: true})
	if err != nil {
		return nil, stacktrace.Propagate(err, "failed to list missions")
	}
	if query == "" {
		sortMissionsForPicker(missions)
		return missions, nil
	}
	rows, err := collectMissionSearchRows(a.client, nil, query)
	if err != nil {
		return nil, stacktrace.Propagate(err, "failed to search missions")
	}
	byID := make(map[string]*database.Mission, len(missions))
	for _, m := range missions {
		byID[m.ID] = m
	}
	var matches []*database.Mission
	for _, r := range rows {
		// A hit the list does not hold was removed in between; skip it.
		if m, ok := byID[r.missionID]; ok {
			matches = append(matches, m)
		}
	}
	return matches, nil
}

// rexAttachItem is one picker row: the session name (else the prompt) on the
// first line, and the repo, status and short ID on Rex's quieter second line.
// Nothing goes in Detail: Rex draws it at the far end of the first line, where
// it narrows a picker whose width only the Rex app sets, cutting off long
// mission names.
func rexAttachItem(m *database.Mission, cfg *config.AgencConfig) rexPaletteItem {
	status := getMissionStatus(m.ID, m.Status, m.ClaudeState)
	subtitle := string(status) + " · " + m.ShortID
	if m.IsAdjutant || m.GitRepo != "" {
		subtitle = formatRepoDisplay(m.GitRepo, m.IsAdjutant, cfg) + " · " + subtitle
	}
	return rexPaletteItem{
		ID:       m.ID,
		Title:    truncatePrompt(resolveSessionName(m), defaultPromptMaxLen),
		Subtitle: subtitle,
	}
}

// attachMission attaches missionID on behalf of the caller in block and
// prints where its window landed.
func (a rexAttachMission) attachMission(missionID, block string) error {
	resp, err := a.attach(missionID, block)
	if err != nil {
		return stacktrace.Propagate(err, "failed to attach mission")
	}
	return writeRexMissionLocation(a.stdout, rexMissionLocation{SessionID: resp.TerminalSessionID, WindowID: resp.TerminalWindowID, TabIndex: resp.TerminalTabIndex})
}
