package cmd

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/database"
	"github.com/odyssey/agenc/internal/server"
	"github.com/odyssey/agenc/internal/tableprinter"
)

// missionSearchFzfCmd is a hidden command used by fzf's change:reload binding.
// It outputs search results formatted for fzf consumption with tab-separated
// index columns. When query is empty, outputs recent missions sorted by recency.
var missionSearchFzfCmd = &cobra.Command{
	Use:    "search-fzf [query...]",
	Short:  "Search missions (fzf helper)",
	Hidden: true,
	Args:   cobra.ArbitraryArgs,
	RunE:   runMissionSearchFzf,
}

func init() {
	missionCmd.AddCommand(missionSearchFzfCmd)
}

// substringMergeCap limits the number of substring-match rows merged in
// addition to FTS results, mirroring the FTS cap so the picker stays
// scannable even when many missions match.
const substringMergeCap = 30

// searchFzfRow is one row of the mission search-fzf output: the leading
// short-ID is consumed by fzf as the result index; cols are the visible
// table columns (LAST PROMPT, ID, SESSION, REPO, MATCH).
type searchFzfRow struct {
	// missionID is the full UUID, for callers that render their own rows
	// (the Rex attach picker).
	missionID string
	shortID   string
	cols      []string
	// sortTime is COALESCE(last_user_prompt_at, created_at) — the same
	// recency key the empty-query picker sorts on, so search results stay
	// in the date order the user sees before typing.
	sortTime time.Time
	// isDirectIDMatch marks the row produced by resolving the query as a
	// mission ID. It outranks recency: typing a mission's ID has to land the
	// cursor on that mission, not on a newer one that merely mentions the ID.
	isDirectIDMatch bool
}

func runMissionSearchFzf(cmd *cobra.Command, args []string) error {
	query := strings.Join(args, " ")

	if query == "" {
		return printRecentMissionsForFzf()
	}

	client, err := serverClient()
	if err != nil {
		return err
	}

	cfg, _ := readConfig()

	rows, err := collectMissionSearchRows(client, cfg, query)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}

	// Render through tableprinter for alignment
	var buf strings.Builder
	tbl := tableprinter.NewTable("ID", "●", "LAST PROMPT", "SESSION", "REPO", "MATCH").WithWriter(&buf)
	for _, r := range rows {
		tbl.AddRow(toAnySlice(r.cols)...)
	}
	tbl.Print()

	// Output: header line (skip) + data lines prefixed with mission short ID
	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	// First line is the header — fzf will use it if --header-lines is set,
	// but since the caller already has headers, skip it
	for i, line := range lines {
		if i == 0 {
			continue // skip header
		}
		idx := i - 1
		if idx < len(rows) {
			fmt.Printf("%s\t%s\n", rows[idx].shortID, line)
		}
	}

	return nil
}

// missionSearchClient is the part of the server client the mission search
// uses, so the Rex attach picker can share the search and tests can fake it.
type missionSearchClient interface {
	GetMission(id string) (*database.Mission, error)
	SearchMissions(query string, limit int) ([]server.SearchMissionsResponse, error)
	ListMissions(req server.ListMissionsRequest) ([]*database.Mission, error)
}

// collectMissionSearchRows runs the mission search for a non-empty query: a
// direct mission-ID match, full-text search over session content, then
// substring matches over title, prompt and repo, sorted by sortSearchRows.
// The rows' cols are colored for fzf; a caller that needs plain text renders
// its own from missionID.
func collectMissionSearchRows(client missionSearchClient, cfg *config.AgencConfig, query string) ([]searchFzfRow, error) {
	var rows []searchFzfRow
	seenMissionIDs := make(map[string]bool)

	// If the query looks like a mission ID, try direct resolution first.
	// Mission IDs aren't in the FTS content index, so without this the
	// picker would return no results when searching by ID.
	if looksLikeMissionID(query) {
		if m, resolveErr := client.GetMission(query); resolveErr == nil {
			session := resolveSessionName(m)
			repo := formatRepoDisplayForPicker(m.GitRepo, m.IsAdjutant, cfg)
			lastPrompt := formatLastPrompt(m.LastUserPromptAt, m.CreatedAt)
			rows = append(rows, searchFzfRow{
				missionID:       m.ID,
				shortID:         m.ShortID,
				cols:            []string{m.ShortID, attachedDotForPicker(m.IsAttached), lastPrompt, session, repo, ""},
				sortTime:        missionRecency(m.LastUserPromptAt, m.CreatedAt),
				isDirectIDMatch: true,
			})
			seenMissionIDs[m.ID] = true
		}
	}

	// Full-text search on session content
	results, err := client.SearchMissions(query, 30)
	if err != nil {
		return nil, err
	}

	for _, r := range results {
		if seenMissionIDs[r.MissionID] {
			continue
		}
		seenMissionIDs[r.MissionID] = true

		shortID := r.ShortID
		if shortID == "" && len(r.MissionID) >= 8 {
			shortID = r.MissionID[:8]
		}

		session := r.ResolvedSessionTitle
		if session == "" {
			session = truncatePrompt(r.Prompt, 30)
		} else {
			session = truncatePrompt(session, 30)
		}

		repo := formatRepoDisplayForPicker(r.GitRepo, false, cfg)

		snippet := strings.ReplaceAll(r.Snippet, "\n", " ")
		snippet = database.ColorizeSnippet(snippet)

		lastPrompt := formatLastPromptFromStrings(r.LastUserPromptAt, r.CreatedAt)

		rows = append(rows, searchFzfRow{
			missionID: r.MissionID,
			shortID:   shortID,
			cols:      []string{shortID, attachedDotForPicker(r.IsAttached), lastPrompt, session, repo, snippet},
			sortTime:  recencyFromStrings(r.LastUserPromptAt, r.CreatedAt),
		})
	}

	// Merge: case-insensitive substring matches over ListMissions for
	// missions not seen via FTS. This recovers unprompted missions and
	// any whose ResolvedSessionTitle/repo aren't in the FTS index.
	rows = appendSubstringMatches(client, cfg, rows, query, seenMissionIDs)
	sortSearchRows(rows)
	return rows, nil
}

// appendSubstringMatches walks ListMissions and appends rows for missions
// not already seen via FTS that match the query as a case-insensitive
// substring of ResolvedSessionTitle, Prompt, or GitRepo. Capped at
// substringMergeCap. ListMissions errors are tolerated silently — FTS
// results alone are returned.
func appendSubstringMatches(
	client missionSearchClient,
	cfg *config.AgencConfig,
	rows []searchFzfRow,
	query string,
	seenMissionIDs map[string]bool,
) []searchFzfRow {
	allMissions, listErr := client.ListMissions(server.ListMissionsRequest{IncludeArchived: true})
	if listErr != nil {
		return rows
	}
	lowerQuery := strings.ToLower(query)
	appended := 0
	for _, m := range allMissions {
		if appended >= substringMergeCap {
			break
		}
		if seenMissionIDs[m.ID] {
			continue
		}
		if !matchMissionSubstring(m, lowerQuery) {
			continue
		}
		seenMissionIDs[m.ID] = true
		appended++

		session := truncatePrompt(resolveSessionName(m), 30)
		repo := formatRepoDisplayForPicker(m.GitRepo, m.IsAdjutant, cfg)
		lastPrompt := formatLastPrompt(m.LastUserPromptAt, m.CreatedAt)
		rows = append(rows, searchFzfRow{
			missionID: m.ID,
			shortID:   m.ShortID,
			cols:      []string{m.ShortID, attachedDotForPicker(m.IsAttached), lastPrompt, session, repo, ""},
			sortTime:  missionRecency(m.LastUserPromptAt, m.CreatedAt),
		})
	}
	return rows
}

// matchMissionSubstring returns true if the lowercased query is a substring
// of any of the mission's lowercased ResolvedSessionTitle (via resolveSessionName),
// initial Prompt, or GitRepo. Empty fields cannot match a non-empty query.
func matchMissionSubstring(m *database.Mission, lowerQuery string) bool {
	title := resolveSessionName(m)
	if strings.Contains(strings.ToLower(title), lowerQuery) {
		return true
	}
	if strings.Contains(strings.ToLower(m.Prompt), lowerQuery) {
		return true
	}
	if strings.Contains(strings.ToLower(m.GitRepo), lowerQuery) {
		return true
	}
	return false
}

// sortSearchRows sorts search rows in-place using two tiers:
//  1. The direct mission-ID match first, so typing a mission's ID lands the
//     cursor on that mission rather than on a newer row that merely mentions
//     the ID in its prompt, title, or indexed session content
//  2. COALESCE(last_user_prompt_at, created_at) DESC — the same recency key
//     the empty-query picker sorts on, so typing a query does not reshuffle
//     the list into FTS-rank order
//
// The empty-query picker floats needs_attention missions above its date tier;
// search rows cannot match that, because SearchMissionsResponse carries no
// claude_state to tier on.
//
// The sort is stable, so rows sharing a tier and a timestamp keep the order
// they were merged in (FTS rank, then substring).
func sortSearchRows(rows []searchFzfRow) {
	sort.SliceStable(rows, func(i, j int) bool {
		// Tier 1: the direct mission-ID match
		if rows[i].isDirectIDMatch != rows[j].isDirectIDMatch {
			return rows[i].isDirectIDMatch
		}
		// Tier 2: COALESCE(last_user_prompt_at, created_at) DESC
		return rows[i].sortTime.After(rows[j].sortTime)
	})
}

// missionRecency returns COALESCE(lastUserPromptAt, createdAt).
func missionRecency(lastUserPromptAt *time.Time, createdAt time.Time) time.Time {
	if lastUserPromptAt != nil {
		return *lastUserPromptAt
	}
	return createdAt
}

// recencyFromStrings is missionRecency over the RFC3339 timestamps that
// SearchMissionsResponse carries across JSON. Unparseable values fall back to
// the zero time, which sorts such rows to the bottom.
func recencyFromStrings(lastUserPromptAt *string, createdAtRFC3339 string) time.Time {
	if lastUserPromptAt != nil {
		if t, err := time.Parse(time.RFC3339, *lastUserPromptAt); err == nil {
			return t
		}
	}
	createdAt, _ := time.Parse(time.RFC3339, createdAtRFC3339)
	return createdAt
}

// formatLastPromptFromStrings parses the RFC3339 timestamps that
// SearchMissionsResponse carries (over JSON) and delegates to formatLastPrompt.
// Returns "--" when the prompt timestamp is nil or unparseable.
func formatLastPromptFromStrings(lastUserPromptAt *string, createdAtRFC3339 string) string {
	var promptPtr *time.Time
	if lastUserPromptAt != nil {
		if t, err := time.Parse(time.RFC3339, *lastUserPromptAt); err == nil {
			promptPtr = &t
		}
	}
	createdAt, _ := time.Parse(time.RFC3339, createdAtRFC3339)
	return formatLastPrompt(promptPtr, createdAt)
}

func printRecentMissionsForFzf() error {
	client, err := serverClient()
	if err != nil {
		return err
	}

	missions, err := client.ListMissions(server.ListMissionsRequest{IncludeArchived: true})
	if err != nil {
		return err
	}

	sortMissionsForPicker(missions)
	entries := buildMissionPickerEntries(missions, 30)

	var buf strings.Builder
	tbl := tableprinter.NewTable("ID", "●", "LAST PROMPT", "SESSION", "REPO", "MATCH").WithWriter(&buf)
	for _, e := range entries {
		tbl.AddRow(e.ShortID, attachedDotForPicker(e.IsAttached), e.LastPrompt, e.Session, e.Repo, "")
	}
	tbl.Print()

	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	for i, line := range lines {
		if i == 0 {
			continue
		}
		idx := i - 1
		if idx < len(entries) {
			fmt.Printf("%s\t%s\n", entries[idx].ShortID, line)
		}
	}

	return nil
}
