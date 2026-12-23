package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/odyssey/agenc/internal/claudebin"
	"github.com/odyssey/agenc/internal/claudeconfig"
	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/database"
	"github.com/odyssey/agenc/internal/mission"
	"github.com/odyssey/agenc/internal/rex"
	"github.com/odyssey/agenc/internal/terminal"
)

// MissionResponse is the JSON representation of a mission returned by the API.
type MissionResponse struct {
	ID                   string     `json:"id"`
	ShortID              string     `json:"short_id"`
	Prompt               string     `json:"prompt"`
	Status               string     `json:"status"`
	GitRepo              string     `json:"git_repo"`
	LastHeartbeat        *time.Time `json:"last_heartbeat"`
	LastUserPromptAt     *time.Time `json:"last_user_prompt_at"`
	SessionName          string     `json:"session_name"`
	SessionNameUpdatedAt *time.Time `json:"session_name_updated_at"`
	Source               *string    `json:"source"`
	SourceID             *string    `json:"source_id"`
	SourceMetadata       *string    `json:"source_metadata"`
	ConfigCommit         *string    `json:"config_commit"`
	TmuxPane             *string    `json:"tmux_pane"`
	PromptCount          int        `json:"prompt_count"`
	CreatedAt            time.Time  `json:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at"`

	// ClaudePassthroughArgs is the verbatim Claude CLI argv the mission was
	// created with after the `--` separator — model and effort included —
	// appended after everything the claudeArgs config chain contributes.
	ClaudePassthroughArgs []string `json:"claude_passthrough_args"`

	// ClaudeEnv holds the environment variables the mission was created with,
	// injected into its Claude process environment at every spawn.
	ClaudeEnv map[string]string `json:"claude_env"`

	// ResolvedSessionTitle is derived from the active session's title chain:
	// custom_title > agenc_custom_title > auto_summary. Empty if no session exists.
	ResolvedSessionTitle string `json:"resolved_session_title"`

	// TerminalSessionID and TerminalWindowID say where a just-created mission's
	// window landed. Only the create handler sets them, and only for a
	// non-headless create that linked the window into a user session on a
	// backend that can report it (Rex). Empty everywhere else.
	TerminalSessionID string `json:"terminal_session_id,omitempty"`
	TerminalWindowID  string `json:"terminal_window_id,omitempty"`
	// TerminalTabIndex is that window's place in the session's tab order,
	// counted from 1; 0 when the backend cannot say.
	TerminalTabIndex int `json:"terminal_tab_index,omitempty"`

	// NotShown is true when the caller of a create ran in a terminal session
	// but the new mission's window is not shown in any. Only the create handler
	// sets it. The mission exists and can be attached.
	NotShown bool `json:"not_shown,omitempty"`

	// IsAdjutant is true if the mission has a .adjutant marker file.
	IsAdjutant bool `json:"is_adjutant"`

	// ClaudeState is the current state of Claude in this mission. Nil when the
	// wrapper is not running. Possible values: "idle", "busy", "needs_attention", "quota_blocked".
	ClaudeState *string `json:"claude_state"`

	// IsAttached is true if the mission's tmux pane is currently linked into a
	// session outside the pool. Computed live per request; never persisted.
	IsAttached bool `json:"is_attached"`

	// PeerName is the name Claude Code's ListAgents tool prints for this
	// mission's live session, and the name its SendMessage tool addresses.
	// Empty when the mission has no live Claude session.
	PeerName string `json:"peer_name"`

	// PeerTmuxTarget is the full "session:@window.%pane" location Claude Code
	// reports for this mission's live session — the form ListAgents prints,
	// not the bare pane ID in TmuxPane. Empty when there is no live session.
	PeerTmuxTarget string `json:"peer_tmux_target"`
}

// ToMission converts a MissionResponse to a database.Mission.
func (mr *MissionResponse) ToMission() *database.Mission {
	return &database.Mission{
		ID:                    mr.ID,
		ShortID:               mr.ShortID,
		Prompt:                mr.Prompt,
		Status:                mr.Status,
		GitRepo:               mr.GitRepo,
		LastHeartbeat:         mr.LastHeartbeat,
		LastUserPromptAt:      mr.LastUserPromptAt,
		SessionName:           mr.SessionName,
		SessionNameUpdatedAt:  mr.SessionNameUpdatedAt,
		Source:                mr.Source,
		SourceID:              mr.SourceID,
		SourceMetadata:        mr.SourceMetadata,
		ConfigCommit:          mr.ConfigCommit,
		TmuxPane:              mr.TmuxPane,
		PromptCount:           mr.PromptCount,
		CreatedAt:             mr.CreatedAt,
		UpdatedAt:             mr.UpdatedAt,
		ClaudePassthroughArgs: mr.ClaudePassthroughArgs,
		ClaudeEnv:             mr.ClaudeEnv,
		ResolvedSessionTitle:  mr.ResolvedSessionTitle,
		IsAdjutant:            mr.IsAdjutant,
		ClaudeState:           mr.ClaudeState,
		IsAttached:            mr.IsAttached,
		PeerName:              mr.PeerName,
		PeerTmuxTarget:        mr.PeerTmuxTarget,
	}
}

func toMissionResponse(m *database.Mission) MissionResponse {
	return MissionResponse{
		ID:                    m.ID,
		ShortID:               m.ShortID,
		Prompt:                m.Prompt,
		Status:                m.Status,
		GitRepo:               m.GitRepo,
		LastHeartbeat:         m.LastHeartbeat,
		LastUserPromptAt:      m.LastUserPromptAt,
		SessionName:           m.SessionName,
		SessionNameUpdatedAt:  m.SessionNameUpdatedAt,
		Source:                m.Source,
		SourceID:              m.SourceID,
		SourceMetadata:        m.SourceMetadata,
		ConfigCommit:          m.ConfigCommit,
		TmuxPane:              m.TmuxPane,
		PromptCount:           m.PromptCount,
		CreatedAt:             m.CreatedAt,
		UpdatedAt:             m.UpdatedAt,
		ClaudePassthroughArgs: m.ClaudePassthroughArgs,
		ClaudeEnv:             m.ClaudeEnv,
		ResolvedSessionTitle:  m.ResolvedSessionTitle,
		IsAdjutant:            m.IsAdjutant,
		IsAttached:            m.IsAttached,
		PeerName:              m.PeerName,
		PeerTmuxTarget:        m.PeerTmuxTarget,
		// ClaudeState intentionally omitted — it is set post-conversion by
		// enrichMissionResponse; database.Mission.ClaudeState is always nil here.
	}
}

func toMissionResponses(missions []*database.Mission) []MissionResponse {
	result := make([]MissionResponse, len(missions))
	for i, m := range missions {
		result[i] = toMissionResponse(m)
	}
	return result
}

// resolveSessionTitle returns the best display title from a session using
// the same priority chain as tmux reconciliation (custom_title >
// agenc_custom_title > auto_summary). Returns "" if no title is available.
func resolveSessionTitle(s *database.Session) string {
	if s == nil {
		return ""
	}
	if s.CustomTitle != "" {
		return s.CustomTitle
	}
	if s.AgencCustomTitle != "" {
		return s.AgencCustomTitle
	}
	return s.AutoSummary
}

// enrichMissionWithSessionTitle populates the ResolvedSessionTitle field
// on a mission by looking up its active session.
func (s *Server) enrichMissionWithSessionTitle(m *database.Mission) {
	activeSession, err := s.db.GetActiveSession(m.ID)
	if err != nil {
		return
	}
	m.ResolvedSessionTitle = resolveSessionTitle(activeSession)
}

// markMissionsAttached sets IsAttached on each mission via a single live tmux
// query for the linked-pane set. If tmux is unreachable the set is empty and
// every mission is reported unattached.
func (s *Server) markMissionsAttached(missions []*database.Mission) {
	linkedPanes := s.linkedPaneIDs()
	for _, m := range missions {
		m.IsAttached = computeMissionAttached(m.TmuxPane, linkedPanes)
	}
}

// markMissionsPeers sets PeerName and PeerTmuxTarget on each mission from a
// single read of Claude Code's session registry — the same registry backing
// Claude Code's ListAgents tool, which is what makes the values joinable
// against what an agent sees there.
//
// Records whose process is gone are ignored: Claude Code can leave a record
// behind after a session dies, and a stale peer name addresses whichever
// session inherited it. A registry AgenC cannot read leaves every mission
// without a peer, which callers render as "unknown" rather than "not running".
func (s *Server) markMissionsPeers(missions []*database.Mission) {
	missionSessions, err := claudeconfig.ListMissionSessions(s.agencDirpath)
	if err != nil {
		s.logger.Printf("Warning: failed to read Claude Code's session registry, so mission peer names are unavailable: %v", err)
		return
	}

	sessionsByMission := make(map[string]claudeconfig.MissionSession, len(missionSessions))
	for _, missionSession := range missionSessions {
		if !IsProcessRunning(missionSession.PID) {
			continue
		}
		sessionsByMission[missionSession.MissionID] = missionSession
	}

	for _, m := range missions {
		missionSession, found := sessionsByMission[m.ID]
		if !found {
			continue
		}
		m.PeerName = missionSession.PeerName
		m.PeerTmuxTarget = missionSession.TmuxTarget
	}
}

const wrapperQueryTimeout = 500 * time.Millisecond

// wrapperStatusResponse mirrors the wrapper's StatusResponse for JSON decoding
// without importing the wrapper package (which would create an import cycle).
type wrapperStatusResponse struct {
	ClaudeState string `json:"claude_state"`
}

// errWrapperNotRunning reports that a mission has no live wrapper process, so
// there is no Claude state to read. Returned instead of a transport error so
// the reason shows up in logs and in any future caller that wants to branch on
// it; probeWrapperClaudeState currently treats it like any other non-timeout
// failure.
var errWrapperNotRunning = errors.New("wrapper process is not running")

// queryWrapperStatus asks a mission's wrapper for its status over the wrapper's
// unix socket, within the given budget. The error is returned rather than
// flattened to nil so callers can tell a missing wrapper from a slow one.
func (s *Server) queryWrapperStatus(missionID string, timeout time.Duration) (wrapperStatusResponse, error) {
	var status wrapperStatusResponse

	pidFilepath := config.GetMissionPIDFilepath(s.agencDirpath, missionID)
	pid, err := ReadPID(pidFilepath)
	if err != nil || pid == 0 || !IsProcessRunning(pid) {
		return status, errWrapperNotRunning
	}

	socketFilepath := config.GetMissionSocketFilepath(s.agencDirpath, missionID)
	httpClient := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return net.DialTimeout("unix", socketFilepath, timeout)
			},
		},
		Timeout: timeout,
	}

	resp, err := httpClient.Get("http://wrapper/status")
	if err != nil {
		return status, err
	}
	defer resp.Body.Close()

	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		return status, err
	}
	return status, nil
}

// queryWrapperClaudeState queries the wrapper for a running mission's Claude state.
// Returns nil if the wrapper is not running or unreachable.
func (s *Server) queryWrapperClaudeState(missionID string) *string {
	status, err := s.queryWrapperStatus(missionID, wrapperQueryTimeout)
	if err != nil {
		return nil
	}
	return &status.ClaudeState
}

// enrichMissionResponse populates transient fields (ClaudeState, IsAdjutant)
// by querying the running wrapper and checking the filesystem.
func (s *Server) enrichMissionResponse(resp *MissionResponse) {
	resp.ClaudeState = s.queryWrapperClaudeState(resp.ID)
	resp.IsAdjutant = config.IsMissionAdjutant(s.agencDirpath, resp.ID)
}

// handleListMissions handles GET /missions.
// Query params:
//   - include_archived=true — include archived missions
//   - tmux_pane=<id> — return the single mission running in the given tmux pane
func (s *Server) handleListMissions(w http.ResponseWriter, r *http.Request) error {
	// If tmux_pane is specified, return the single mission for that pane
	tmuxPane := r.URL.Query().Get("tmux_pane")
	if tmuxPane != "" {
		mission, err := s.db.GetMissionByTmuxPane(tmuxPane)
		if err != nil {
			return newHTTPError(http.StatusInternalServerError, err.Error())
		}
		if mission == nil {
			writeJSON(w, http.StatusOK, []MissionResponse{})
			return nil
		}
		s.enrichMissionWithSessionTitle(mission)
		s.markMissionsAttached([]*database.Mission{mission})
		s.markMissionsPeers([]*database.Mission{mission})
		resp := toMissionResponse(mission)
		s.enrichMissionResponse(&resp)
		writeJSON(w, http.StatusOK, []MissionResponse{resp})
		return nil
	}

	params := database.ListMissionsParams{
		IncludeArchived: r.URL.Query().Get("include_archived") == "true",
	}
	if source := r.URL.Query().Get("source"); source != "" {
		params.Source = &source
	}
	if sourceID := r.URL.Query().Get("source_id"); sourceID != "" {
		params.SourceID = &sourceID
	}
	if sinceStr := r.URL.Query().Get("since"); sinceStr != "" {
		t, err := time.Parse(time.RFC3339, sinceStr)
		if err != nil {
			return newHTTPError(http.StatusBadRequest, "invalid 'since' parameter: expected RFC3339 format")
		}
		params.Since = &t
	}
	if untilStr := r.URL.Query().Get("until"); untilStr != "" {
		t, err := time.Parse(time.RFC3339, untilStr)
		if err != nil {
			return newHTTPError(http.StatusBadRequest, "invalid 'until' parameter: expected RFC3339 format")
		}
		params.Until = &t
	}

	missions, err := s.db.ListMissions(params)
	if err != nil {
		return newHTTPError(http.StatusInternalServerError, err.Error())
	}

	// shown_with_pane narrows to the missions the caller's session shows. The
	// caller sends only its block ID; the backend names the session.
	if shownWithPane := r.URL.Query().Get("shown_with_pane"); shownWithPane != "" {
		session, err := s.resolveRequiredCallerSession("", shownWithPane)
		if err != nil {
			return err
		}
		missions, err = s.missionsShownInSession(missions, session)
		if err != nil {
			return err
		}
	}

	for _, m := range missions {
		s.enrichMissionWithSessionTitle(m)
	}
	s.markMissionsAttached(missions)
	s.markMissionsPeers(missions)

	responses := toMissionResponses(missions)

	var wg sync.WaitGroup
	for i := range responses {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			s.enrichMissionResponse(&responses[idx])
		}(i)
	}
	wg.Wait()

	writeJSON(w, http.StatusOK, responses)
	return nil
}

// missionsShownInSession keeps the missions whose pane the given session shows.
// When the terminal cannot say, that is an error rather than a list with
// missions missing, unless no terminal server is running: then no session can
// be showing anything.
func (s *Server) missionsShownInSession(missions []*database.Mission, session string) ([]*database.Mission, error) {
	paneSessions, err := s.terminal.LinkedSessions()
	if err != nil && !errors.Is(err, terminal.ErrNoServer) {
		return nil, newHTTPErrorf(http.StatusInternalServerError, "could not ask the terminal which missions this session shows: %v", err)
	}
	var kept []*database.Mission
	for _, m := range missions {
		if m.TmuxPane == nil {
			continue
		}
		for _, name := range paneSessions[*m.TmuxPane] {
			if name == session {
				kept = append(kept, m)
				break
			}
		}
	}
	return kept, nil
}

// handleGetMission handles GET /missions/{id}.
func (s *Server) handleGetMission(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")

	resolvedID, err := s.db.ResolveMissionID(id)
	if err != nil {
		return newHTTPError(http.StatusNotFound, "mission not found: "+id)
	}

	mission, err := s.db.GetMission(resolvedID)
	if err != nil {
		return newHTTPError(http.StatusInternalServerError, err.Error())
	}
	if mission == nil {
		return newHTTPError(http.StatusNotFound, "mission not found: "+id)
	}

	s.enrichMissionWithSessionTitle(mission)
	s.markMissionsAttached([]*database.Mission{mission})
	s.markMissionsPeers([]*database.Mission{mission})
	resp := toMissionResponse(mission)
	s.enrichMissionResponse(&resp)
	writeJSON(w, http.StatusOK, resp)
	return nil
}

// CreateMissionRequest is the JSON body for POST /missions.
type CreateMissionRequest struct {
	Repo   string `json:"repo"`
	Prompt string `json:"prompt"`
	// TmuxSession is the name of the user's currently-attached tmux session.
	// Used only when Source is empty (the user-terminal spawn path). When
	// Source is "mission", the link-set is derived server-side from the
	// parent mission's current tmux state and TmuxSession is ignored.
	// See "Calling pane and session resolution" in docs/system-architecture.md.
	TmuxSession string `json:"tmux_session"`
	// CallingPane is the pane the caller runs in, sent instead of TmuxSession
	// by a caller with no tmux session (under Rex, the "block:<uuid>" in
	// $REX_BLOCK). When TmuxSession is empty, the server resolves the session
	// as the backend's SessionOfPane(CallingPane).
	CallingPane string `json:"calling_pane"`
	Headless    bool   `json:"headless"`
	Adjutant    bool   `json:"adjutant"`
	// Source identifies what kind of caller created this mission and acts
	// as the dispatch key for UI affordance at spawn time:
	//   "mission" → mirror parent mission's tmux link-set (parent UUID in SourceID)
	//   "cron"    → pool-only (cron UUID in SourceID)
	//   ""        → use TmuxSession (user-terminal path)
	// Source/SourceID also persist to the missions row as durable provenance.
	Source         string `json:"source"`
	SourceID       string `json:"source_id"`
	SourceMetadata string `json:"source_metadata"`
	CloneFrom      string `json:"clone_from"`
	NoFocus        bool   `json:"no_focus"`

	// ClaudePassthroughArgs is Claude CLI argv to hand to this mission's Claude
	// process verbatim, appended after everything the claudeArgs config chain
	// contributes. It is the only per-mission channel for Claude flags, model and
	// effort included. Not validated against anything: `agenc mission new`
	// is a trusted-caller surface (the caller can run `claude` with any flag
	// directly), and screening the list would defeat the point of a channel that
	// supports a new Claude flag without an AgenC change.
	ClaudePassthroughArgs []string `json:"claude_passthrough_args"`

	// ClaudeEnv holds environment variables to inject into this mission's Claude
	// process environment, and nothing else's. Validated before anything is
	// persisted: a name a shell cannot expand would be delivered to the process
	// and then be unreadable by the hook that is the only consumer, and the HTTP
	// API is reachable by clients that never went through the CLI's parsing.
	ClaudeEnv map[string]string `json:"claude_env"`
}

// notShown reports whether a caller that ran in a terminal session was left
// without the new mission's window in any session.
func (req CreateMissionRequest) notShown(shown bool) bool {
	return !shown && !req.Headless && (req.TmuxSession != "" || req.CallingPane != "")
}

// resolveTrustedMcpServers reads the MCP trust configuration for a repo from
// cached config, mirroring the wrapper's loadTrustedMcpServers. Returns nil for
// adjutant/blank missions (empty repo name) or when no repo config exists — a
// nil result yields a bare trust entry (hasTrustDialogAccepted=true) whose
// per-server MCP consent re-establishes on the next real create.
func (s *Server) resolveTrustedMcpServers(gitRepoName string) *config.TrustedMcpServers {
	if gitRepoName == "" {
		return nil
	}
	rc, ok := s.getConfig().GetRepoConfig(gitRepoName)
	if !ok {
		return nil
	}
	return rc.TrustedMcpServers
}

// seedMissionTrustBestEffort seeds the agent-dir trust entry for a mission into
// the real ~/.claude.json (or $CLAUDE_CONFIG_DIR/.claude.json) so the first
// Claude in the mission does not hit a blocking trust dialog (State Y). It logs
// loudly and continues on failure (P-4): the mission is created; a missing trust
// entry only surfaces as a one-time dialog, not data loss. Call after the
// mission dir is built and before the wrapper spawns.
func (s *Server) seedMissionTrustBestEffort(agentDirpath, gitRepoName, shortID string) {
	if err := s.seedMissionTrust(agentDirpath, s.resolveTrustedMcpServers(gitRepoName)); err != nil {
		s.logger.Printf("ERROR: failed to seed trust entry for mission %s: %v (mission created; expect a one-time trust dialog)", shortID, err)
	}
}

// validateCreateMissionClaudeInputs checks the parts of a create request that
// are handed on to Claude. The CLI's own flag parsing already rejects a
// malformed one, so this is the guard for the HTTP API, which any client can
// reach. Returns an HTTP 400 error, ready to return from a handler.
func validateCreateMissionClaudeInputs(req CreateMissionRequest) error {
	if err := mission.ValidateMissionEnv(req.ClaudeEnv); err != nil {
		return newHTTPError(http.StatusBadRequest, err.Error())
	}
	return nil
}

// isUnattendedRequest reports whether nobody is at the keyboard for this
// create: a headless spawn or one fired by cron. It is the one statement of
// the rule, shared by the stored flag (which the idle reaper reads) and the
// wrapper's --unattended flag.
func isUnattendedRequest(req CreateMissionRequest) bool {
	return req.Headless || req.Source == CronMissionSource
}

// buildCreateMissionParams translates a create request into the database
// creation params. The optional string fields are pointers on the row, so an
// unset one must stay nil rather than become an empty string.
func buildCreateMissionParams(req CreateMissionRequest) *database.CreateMissionParams {
	createParams := &database.CreateMissionParams{
		ClaudePassthroughArgs: req.ClaudePassthroughArgs,
		ClaudeEnv:             req.ClaudeEnv,
		Unattended:            isUnattendedRequest(req),
	}
	if req.Source != "" {
		createParams.Source = &req.Source
	}
	if req.SourceID != "" {
		createParams.SourceID = &req.SourceID
	}
	if req.SourceMetadata != "" {
		createParams.SourceMetadata = &req.SourceMetadata
	}
	return createParams
}

// checkCreateMissionPreconditions refuses a create that cannot succeed. It
// runs before any state mutation, so a refused create leaves nothing behind.
func (s *Server) checkCreateMissionPreconditions(req CreateMissionRequest) error {
	// Enforce the attached-mission cap. A create "will attach" when it is not
	// headless AND resolveLinkSessions returns a non-pool target set. Headless
	// creates and pool-only creates (cron, child-mission-of-pool-only-parent,
	// or user with no TmuxSession) bypass naturally with willAttach=false.
	willAttach := !req.Headless && len(s.resolveLinkSessions(req)) > 0
	if err := checkAttachedMissionLimit(s.getConfig(), s.countAttachedToNonPool(), willAttach); err != nil {
		return err
	}

	if err := validateCreateMissionClaudeInputs(req); err != nil {
		return err
	}

	// A mission needs a tmux pane to live in, and AgenC does not create the
	// tmux server itself.
	if err := s.requireTmuxServerForMissionCreate(req); err != nil {
		return err
	}

	// A mission whose wrapper cannot find claude is only a window that fails,
	// and the create handler would hide that behind a 201, because it logs a
	// failed spawn rather than returning it.
	if _, err := s.preflightClaude(); err != nil {
		return newHTTPErrorf(http.StatusInternalServerError, "cannot start a mission: %s", err.Error())
	}
	return nil
}

// handleCreateMission handles POST /missions.
// Creates a mission record, sets up the mission directory, and spawns the
// wrapper process in the caller's tmux session (or headless).
func (s *Server) handleCreateMission(w http.ResponseWriter, r *http.Request) error {
	var req CreateMissionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return newHTTPError(http.StatusBadRequest, "invalid request body: "+err.Error())
	}

	s.resolveCreateCallerSession(&req)

	// Before any state mutation, and before the clone-from branch below, so
	// both paths are covered.
	if err := s.checkCreateMissionPreconditions(req); err != nil {
		return err
	}

	createParams := buildCreateMissionParams(req)
	// Handle clone-from request
	if req.CloneFrom != "" {
		return s.handleCreateClonedMission(w, req, createParams)
	}

	// Determine git repo name and clone source
	gitRepoName := req.Repo
	var gitCloneDirpath string
	if gitRepoName != "" {
		// The library path gets git fetch, git reset --hard and a copy into the
		// mission, so a name that would leave the library is refused.
		var err error
		gitCloneDirpath, err = mission.LibraryRepoDirpath(s.agencDirpath, gitRepoName)
		if err != nil {
			return newHTTPError(http.StatusBadRequest, err.Error())
		}
	}

	// Create database record
	missionRecord, err := s.db.CreateMission(gitRepoName, createParams)
	if err != nil {
		return newHTTPErrorf(http.StatusInternalServerError, "failed to create mission: %s", err.Error())
	}

	// For adjutant missions, write marker file before creating mission dir
	if req.Adjutant {
		missionDirpath := config.GetMissionDirpath(s.agencDirpath, missionRecord.ID)
		if err := os.MkdirAll(missionDirpath, 0755); err != nil {
			return newHTTPErrorf(http.StatusInternalServerError, "failed to create mission directory: %s", err.Error())
		}
		markerFilepath := config.GetMissionAdjutantMarkerFilepath(s.agencDirpath, missionRecord.ID)
		if err := os.WriteFile(markerFilepath, []byte{}, 0644); err != nil {
			return newHTTPErrorf(http.StatusInternalServerError, "failed to write adjutant marker: %s", err.Error())
		}
		// Adjutant missions have no repo
		gitRepoName = ""
		gitCloneDirpath = ""
	}

	// Force-pull the library clone if it hasn't been fetched recently.
	// This prevents missions from starting with a stale copy of the repo.
	if gitCloneDirpath != "" && mission.IsRepoStale(gitCloneDirpath, 24*time.Hour) {
		s.logger.Printf("Mission create: force-pulling stale repo '%s' before copy", gitRepoName)
		if err := mission.ForceUpdateRepo(gitCloneDirpath); err != nil {
			s.logger.Printf("Mission create: failed to pull stale repo '%s': %v (proceeding with stale copy)", gitRepoName, err)
		}
	}

	// Create mission directory structure
	if _, err := mission.CreateMissionDir(s.logger, s.agencDirpath, missionRecord.ID, gitRepoName, gitCloneDirpath); err != nil {
		return newHTTPErrorf(http.StatusInternalServerError, "failed to create mission directory: %s", err.Error())
	}

	// Seed the mission's agent-dir trust entry BEFORE spawning (State Y).
	agentDirpath := config.GetMissionAgentDirpath(s.agencDirpath, missionRecord.ID)
	s.seedMissionTrustBestEffort(agentDirpath, gitRepoName, missionRecord.ShortID)

	// Spawn wrapper process
	shown, err := s.spawnWrapper(missionRecord, req)
	if err != nil {
		s.logger.Printf("Failed to spawn wrapper for mission %s: %v", missionRecord.ShortID, err)
		// Mission was created successfully, just the wrapper failed
		// Return the mission but log the error
	}

	// Best-effort: surface cron-triggered missions as notifications so the
	// user can find them via 'agenc notification manage' without polling.
	if req.Source == "cron" {
		s.createCronTriggeredNotification(missionRecord, req)
	}

	resp := toMissionResponse(missionRecord)
	resp.NotShown = req.notShown(shown)
	if shown {
		s.fillTerminalLocation(&resp, missionRecord)
	}

	writeJSON(w, http.StatusCreated, resp)
	return nil
}

// fillTerminalLocation sets resp's terminal session, window and tab place when
// the backend can say where the new mission's window is. Call it only when
// spawnWrapper showed the window in a user session: a window left in the pool
// must not be reported, or the caller would switch into the pool. A lookup
// failure is logged and leaves the fields empty.
func (s *Server) fillTerminalLocation(resp *MissionResponse, missionRecord *database.Mission) {
	resp.TerminalSessionID, resp.TerminalWindowID, resp.TerminalTabIndex = s.terminalLocation(missionRecord)
}

// terminalLocation returns the terminal session and window IDs of the
// mission's window and its tab place, or zero values when the backend cannot
// say. The
// same rule as fillTerminalLocation applies: call it only once the window is
// shown in the caller's session. A lookup failure is logged.
func (s *Server) terminalLocation(missionRecord *database.Mission) (sessionID, windowID string, tabIndex int) {
	if missionRecord.TmuxPane == nil {
		return "", "", 0
	}
	locator, ok := s.terminal.(windowLocator)
	if !ok {
		return "", "", 0
	}
	sessionID, windowID, tabIndex, err := locator.WindowLocation(*missionRecord.TmuxPane)
	if err != nil {
		s.logger.Printf("Warning: failed to locate window of mission %s: %v", missionRecord.ShortID, err)
		return "", "", 0
	}
	return sessionID, windowID, tabIndex
}

// windowLocator is implemented by terminal backends that can say which session
// and window hold a pane. It is optional, so the Backend interface stays small.
type windowLocator interface {
	WindowLocation(paneID string) (sessionID, windowID string, tabIndex int, err error)
}

// The type assertion on s.terminal must never silently stop matching.
var _ windowLocator = (*rex.Backend)(nil)

// createCronTriggeredNotification inserts a notification linked to the
// just-created mission. Failures are logged and never propagated — the
// mission has already been created and must succeed even if notification
// insert fails. Skips insertion if the cron has notifications disabled.
func (s *Server) createCronTriggeredNotification(missionRecord *database.Mission, req CreateMissionRequest) {
	if !s.cronWantsNotifications(req.SourceID) {
		return
	}
	cronName, trigger := parseCronSourceMetadata(req.SourceMetadata)
	n := buildCronTriggeredNotification(missionRecord, req, cronName, trigger)
	if err := s.db.CreateNotification(n); err != nil {
		s.logger.Printf("failed to create cron-triggered notification for mission %s: %v", missionRecord.ShortID, err)
	}
}

// cronWantsNotifications returns whether the cron identified by cronID has
// notifications enabled. Defaults to true when the cron cannot be found in
// cached config — preserves existing behavior for legacy crons or races
// where the cron was deleted between trigger and mission creation.
func (s *Server) cronWantsNotifications(cronID string) bool {
	if cronID == "" {
		return true
	}
	cfg := s.getConfig()
	if cfg == nil {
		return true
	}
	for _, cronCfg := range cfg.Crons {
		if cronCfg.ID == cronID {
			return cronCfg.AreNotificationsEnabled()
		}
	}
	return true
}

// ManualCronTrigger is the trigger value `agenc cron run` writes into a cron
// mission's source metadata. Exported because the command that writes it and
// the server code that reads it must agree on the spelling, and a mismatch is
// silent: the reader simply never matches.
const ManualCronTrigger = "manual"

// parseCronSourceMetadata extracts cron_name and trigger fields from
// source_metadata JSON. Returns ("", "") on missing/malformed input — the
// caller falls back to the source ID for the title.
func parseCronSourceMetadata(metadataJSON string) (cronName, trigger string) {
	if metadataJSON == "" {
		return "", ""
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(metadataJSON), &m); err != nil {
		return "", ""
	}
	return m["cron_name"], m["trigger"]
}

// buildCronTriggeredNotification constructs the notification record for a
// cron-triggered mission. Pure function — no DB access — so it is unit
// testable independent of the HTTP handler.
func buildCronTriggeredNotification(missionRecord *database.Mission, req CreateMissionRequest, cronName, trigger string) *database.Notification {
	titleSubject := cronName
	if titleSubject == "" {
		titleSubject = req.SourceID
	}
	title := sanitizeNotificationLine("Cron triggered: " + titleSubject)

	var bodyParts []string
	if cronName != "" {
		bodyParts = append(bodyParts, "**Cron:** "+cronName)
	}
	if req.SourceID != "" {
		bodyParts = append(bodyParts, "**Cron ID:** "+req.SourceID)
	}
	triggerLabel := "scheduled"
	if trigger == ManualCronTrigger {
		triggerLabel = ManualCronTrigger
	}
	bodyParts = append(bodyParts, "**Trigger:** "+triggerLabel)
	bodyParts = append(bodyParts, "**Mission:** "+missionRecord.ShortID)
	if missionRecord.GitRepo != "" {
		bodyParts = append(bodyParts, "**Repo:** "+missionRecord.GitRepo)
	}
	if req.Prompt != "" {
		preview := req.Prompt
		if len(preview) > cronPromptPreviewMaxBytes {
			preview = preview[:cronPromptPreviewMaxBytes] + "…"
		}
		bodyParts = append(bodyParts, "**Prompt:**\n\n"+preview)
	}

	missionID := missionRecord.ID
	return &database.Notification{
		ID:           uuid.New().String(),
		Kind:         cronTriggeredNotificationKind,
		Title:        title,
		BodyMarkdown: strings.Join(bodyParts, "\n\n"),
		MissionID:    &missionID,
	}
}

const (
	cronTriggeredNotificationKind = "cron.triggered"
	cronPromptPreviewMaxBytes     = 200
)

// handleCreateClonedMission creates a mission by cloning the agent directory
// from an existing mission. The source mission's git_repo carries over.
func (s *Server) handleCreateClonedMission(w http.ResponseWriter, req CreateMissionRequest, createParams *database.CreateMissionParams) error {
	sourceID, err := s.db.ResolveMissionID(req.CloneFrom)
	if err != nil {
		return newHTTPError(http.StatusNotFound, "source mission not found: "+req.CloneFrom)
	}
	sourceMission, err := s.db.GetMission(sourceID)
	if err != nil || sourceMission == nil {
		return newHTTPError(http.StatusNotFound, "source mission not found: "+req.CloneFrom)
	}

	// A clone means "another one of these", so the source mission's Claude args
	// carry over — otherwise a mission deliberately put on a stronger model
	// would silently drop back to the config default when cloned. Passing
	// anything after `--` on the clone command replaces the inherited list
	// wholesale rather than merging into it: two argv lists cannot be merged
	// without knowing which of their flags are scalar, and "pass flags, get
	// exactly those flags" is the predictable rule (Kevin, KEV-97). The CLI
	// reports which of the two happened, so neither is a silent choice.
	if len(createParams.ClaudePassthroughArgs) == 0 {
		createParams.ClaudePassthroughArgs = sourceMission.ClaudePassthroughArgs
	}

	// The mission's environment deliberately does NOT carry over, which is the
	// one asymmetry in this function. The args describe how a mission runs, so "another one of these" means another one run the same
	// way. An environment variable is a marker of what a mission is FOR, and
	// the first thing it marks is a session a Claude Code hook will treat
	// differently — exempting it from a gate, say. A marker that rode silently
	// into every clone is the fail-open leak that got ambient AGENC_*
	// forwarding rejected when this channel was designed: the exemption spreads
	// to missions nobody declared. A clone that needs the marker is given it
	// explicitly, which is one flag and leaves a record on its own row.

	missionRecord, err := s.db.CreateMission(sourceMission.GitRepo, createParams)
	if err != nil {
		return newHTTPErrorf(http.StatusInternalServerError, "failed to create mission: %s", err.Error())
	}

	// Create empty mission dir structure, then copy agent dir from source
	if _, err := mission.CreateMissionDir(s.logger, s.agencDirpath, missionRecord.ID, "", ""); err != nil {
		return newHTTPErrorf(http.StatusInternalServerError, "failed to create mission directory: %s", err.Error())
	}

	srcAgentDirpath := config.GetMissionAgentDirpath(s.agencDirpath, sourceMission.ID)
	dstAgentDirpath := config.GetMissionAgentDirpath(s.agencDirpath, missionRecord.ID)
	if err := mission.CopyAgentDir(s.logger, srcAgentDirpath, dstAgentDirpath); err != nil {
		return newHTTPErrorf(http.StatusInternalServerError, "failed to copy agent directory: %s", err.Error())
	}

	// Seed the cloned mission's agent-dir trust entry before spawn (State Y),
	// using the source mission's repo trust config.
	s.seedMissionTrustBestEffort(dstAgentDirpath, sourceMission.GitRepo, missionRecord.ShortID)

	// Spawn wrapper (may fail for interactive missions without tmux_session — that's OK)
	shown, err := s.spawnWrapper(missionRecord, req)
	if err != nil {
		s.logger.Printf("Failed to spawn wrapper for cloned mission %s: %v", missionRecord.ShortID, err)
	}

	resp := toMissionResponse(missionRecord)
	resp.NotShown = req.notShown(shown)
	writeJSON(w, http.StatusCreated, resp)
	return nil
}

// resolveCallerSession returns the session the caller is in: tmuxSession when
// the CLI sent one (the tmux path, unchanged), otherwise the session the
// backend reports for callingPane. Both empty yields "" and no error; a pane
// the backend cannot place is an error.
func (s *Server) resolveCallerSession(tmuxSession, callingPane string) (string, error) {
	if tmuxSession != "" || callingPane == "" {
		return tmuxSession, nil
	}
	session, err := s.terminal.SessionOfPane(callingPane)
	if err != nil {
		return "", err
	}
	return session, nil
}

// resolveCreateCallerSession fills req.TmuxSession from req.CallingPane when
// only the pane was sent. A pane that cannot be resolved leaves the session
// empty, so the mission spawns pool-only: like every other link-resolution
// failure on create, it must not fail the spawn.
func (s *Server) resolveCreateCallerSession(req *CreateMissionRequest) {
	session, err := s.resolveCallerSession(req.TmuxSession, req.CallingPane)
	if err != nil {
		s.logger.Printf("Warning: could not resolve the session of calling pane %s, mission spawning pool-only: %v", req.CallingPane, err)
		return
	}
	req.TmuxSession = session
}

// resolveRequiredCallerSession is resolveCallerSession for attach and detach,
// which cannot proceed without a session: neither field set, or a pane the
// backend cannot place, is a bad request.
func (s *Server) resolveRequiredCallerSession(tmuxSession, callingPane string) (string, error) {
	if tmuxSession == "" && callingPane == "" {
		return "", newHTTPError(http.StatusBadRequest, "tmux_session or calling_pane is required")
	}
	session, err := s.resolveCallerSession(tmuxSession, callingPane)
	if err != nil {
		return "", newHTTPErrorf(http.StatusBadRequest, "could not resolve the session of calling pane %s: %v", callingPane, err)
	}
	if session == "" {
		return "", newHTTPErrorf(http.StatusBadRequest, "could not resolve the session of calling pane %s: the terminal backend reported no session for it", callingPane)
	}
	return session, nil
}

// resolveLinkSessions returns the set of tmux session names to link a newly-
// created mission's pool window into. The Source field acts as the dispatch
// key:
//   - Source == "mission" → mirror the parent mission's current link-set
//     (every non-pool session the parent's pane is visible in).
//   - Otherwise → fall back to req.TmuxSession as a single-element slice (the
//     user-terminal path), or empty for pool-only.
//
// All failure modes (parent not found, parent has no tmux pane, parent is
// pool-only, tmux query failed) degrade to an empty slice — the caller leaves
// the child pool-only. Spawn must never fail because of a parent-resolution
// problem.
//
// Under a backend whose windows live in exactly one session at a time (Rex),
// LinkedSessions yields at most one session per pane, so a child mirrors at
// most one session. That is also the only safe shape there: ShowWindow into
// several sessions would move the window from one to the next rather than
// link it into each.
func (s *Server) resolveLinkSessions(req CreateMissionRequest) []string {
	if req.Source == "mission" && req.SourceID != "" {
		parent, err := s.db.GetMission(req.SourceID)
		if err != nil || parent == nil {
			s.logger.Printf("Warning: parent mission %s not found, child spawning pool-only", req.SourceID)
			return nil
		}
		if parent.TmuxPane == nil || *parent.TmuxPane == "" {
			s.logger.Printf("Warning: parent mission %s has no tmux pane, child spawning pool-only", database.ShortID(req.SourceID))
			return nil
		}
		sessions := s.linkedPaneSessions()[*parent.TmuxPane]
		if len(sessions) == 0 {
			s.logger.Printf("Info: parent mission %s is pool-only, child spawning pool-only", database.ShortID(req.SourceID))
			return nil
		}
		return sessions
	}
	if req.TmuxSession != "" {
		return []string{req.TmuxSession}
	}
	return nil
}

// spawnWrapper launches the wrapper process for a mission.
// All missions run in a pool window. After the pool window is created, the
// window is linked into zero or more user sessions per resolveLinkSessions
// (source-driven). req.Headless skips all linking. Link failures degrade
// gracefully — the spawn always succeeds as long as the pool window itself
// was created. shown reports whether at least one ShowWindow succeeded, that
// is, whether the window is visible in a user session rather than only the pool.
func (s *Server) spawnWrapper(missionRecord *database.Mission, req CreateMissionRequest) (shown bool, err error) {
	// Build the wrapper command for the pool window.
	// --run-wrapper tells the resume command to run the wrapper directly
	// in the current process rather than going through the attach flow.
	resumeCmd, err := s.buildWrapperResumeCmd(missionRecord.ID, req.Prompt, isUnattendedRequest(req))
	if err != nil {
		return false, err
	}

	// Create the wrapper window in the pool
	paneID, err := s.terminal.CreatePoolWindow(database.ShortID(missionRecord.ID), resumeCmd)
	if err != nil {
		return false, fmt.Errorf("failed to create pool window: %w", err)
	}

	// Store the pane ID
	if err := s.db.SetTmuxPane(missionRecord.ID, paneID); err != nil {
		s.logger.Printf("Warning: failed to store pane ID for mission %s: %v", missionRecord.ShortID, err)
	}
	missionRecord.TmuxPane = &paneID

	if !req.Headless {
		for _, session := range s.resolveLinkSessions(req) {
			if err := s.terminal.ShowWindow(paneID, session, !req.NoFocus); err != nil {
				s.logger.Printf("Warning: failed to link child %s into session %s: %v (continuing)", missionRecord.ShortID, session, err)
				continue
			}
			shown = true
		}
	}

	s.reconcileTmuxWindowTitle(missionRecord.ID)

	return shown, nil
}

const (
	stopTimeout = 10 * time.Second
	stopTick    = 100 * time.Millisecond
)

// handleStopMission handles POST /missions/{id}/stop.
// Sends SIGTERM to the wrapper process, polls for exit, falls back to SIGKILL.
func (s *Server) handleStopMission(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")

	resolvedID, err := s.db.ResolveMissionID(id)
	if err != nil {
		return newHTTPError(http.StatusNotFound, "mission not found: "+id)
	}

	missionRecord, err := s.db.GetMission(resolvedID)
	if err != nil {
		return newHTTPError(http.StatusInternalServerError, err.Error())
	}
	if missionRecord == nil {
		return newHTTPError(http.StatusNotFound, "mission not found: "+id)
	}

	if err := s.stopWrapper(resolvedID); err != nil {
		return newHTTPErrorf(http.StatusInternalServerError, "failed to stop wrapper: %s", err.Error())
	}

	// Clean up pool window (may already be gone if wrapper exited cleanly)
	if missionRecord.TmuxPane != nil {
		_ = s.terminal.DestroyWindow(*missionRecord.TmuxPane)
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "stopped"})
	return nil
}

// stopWrapper gracefully stops a mission's wrapper process. Idempotent — if the
// wrapper is already stopped, returns nil.
func (s *Server) stopWrapper(missionID string) error {
	pidFilepath := config.GetMissionPIDFilepath(s.agencDirpath, missionID)
	pid, err := ReadPID(pidFilepath)
	if err != nil {
		return fmt.Errorf("failed to read mission PID file: %w", err)
	}

	if pid == 0 || !IsProcessRunning(pid) {
		removePIDFileIfOwned(pidFilepath, pid)
		return nil
	}

	process, err := os.FindProcess(pid)
	if err != nil {
		return fmt.Errorf("failed to find wrapper process: %w", err)
	}

	if err := process.Signal(syscall.SIGTERM); err != nil {
		return fmt.Errorf("failed to send SIGTERM to wrapper (PID %d): %w", pid, err)
	}

	deadline := time.Now().Add(stopTimeout)
	for time.Now().Before(deadline) {
		if !IsProcessRunning(pid) {
			removePIDFileIfOwned(pidFilepath, pid)
			return nil
		}
		time.Sleep(stopTick)
	}

	// Force kill if still running
	_ = process.Signal(syscall.SIGKILL)
	removePIDFileIfOwned(pidFilepath, pid)
	return nil
}

// removePIDFileIfOwned removes the PID file only while it still holds pid. A
// replacement wrapper (Rex respawns start the new wrapper before the old one
// dies) may already have written its own PID; deleting that file would make
// the live wrapper look stopped, and the next attach would start a second one.
// A file holding 0 (missing or empty) is removed as before.
func removePIDFileIfOwned(pidFilepath string, pid int) {
	current, err := ReadPID(pidFilepath)
	if err != nil || current != pid {
		return
	}
	_ = os.Remove(pidFilepath)
}

// handleDeleteMission handles DELETE /missions/{id}.
// Stops the wrapper, removes the mission directory, and deletes the DB record.
func (s *Server) handleDeleteMission(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")

	resolvedID, err := s.db.ResolveMissionID(id)
	if err != nil {
		return newHTTPError(http.StatusNotFound, "mission not found: "+id)
	}

	missionRecord, err := s.db.GetMission(resolvedID)
	if err != nil {
		return newHTTPError(http.StatusInternalServerError, err.Error())
	}
	if missionRecord == nil {
		return newHTTPError(http.StatusNotFound, "mission not found: "+id)
	}

	// Stop the wrapper if running and clean up pool window
	if err := s.stopWrapper(resolvedID); err != nil {
		s.logger.Printf("Warning: failed to stop wrapper for mission %s: %v", id, err)
	}
	if missionRecord.TmuxPane != nil {
		_ = s.terminal.DestroyWindow(*missionRecord.TmuxPane)
	}

	// Prune the mission's agent-dir trust entry from the real ~/.claude.json (or
	// $CLAUDE_CONFIG_DIR/.claude.json) so stale entries do not accumulate (State
	// Y). Log loudly and continue on failure (P-4) — a lingering trust entry is
	// harmless and gets swept by the boot-time reconcile pass.
	agentDirpath := config.GetMissionAgentDirpath(s.agencDirpath, resolvedID)
	if err := s.pruneMissionTrust(agentDirpath); err != nil {
		s.logger.Printf("ERROR: failed to prune trust entry for mission %s: %v", missionRecord.ShortID, err)
	}

	// Remove the mission directory
	missionDirpath := config.GetMissionDirpath(s.agencDirpath, resolvedID)
	if _, statErr := os.Stat(missionDirpath); statErr == nil {
		if err := os.RemoveAll(missionDirpath); err != nil {
			return newHTTPErrorf(http.StatusInternalServerError, "failed to remove mission directory: %s", err.Error())
		}
	}

	// Delete from database
	if err := s.db.DeleteMission(resolvedID); err != nil {
		return newHTTPErrorf(http.StatusInternalServerError, "failed to delete mission: %s", err.Error())
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
	return nil
}

// ReloadMissionRequest is the optional JSON body for POST /missions/{id}/reload.
type ReloadMissionRequest struct {
	// Prompt, when non-empty, is appended to the resume command and feeds
	// into Claude's `-c` resume as an initial follow-up message. The mission
	// must have a live tmux pane for prompts to be honored — otherwise the
	// handler returns 400.
	Prompt string `json:"prompt"`

	// Async, when true, queues the reload to fire on claude's next idle
	// (Stop event) instead of reloading immediately. Returns 202 Accepted.
	// Designed for the self-reload case: an agent reloading its own claude
	// avoids killing claude mid-tool-call, preserving the bash tool result
	// in conversation history.
	Async bool `json:"async"`
}

// handleReloadMission handles POST /missions/{id}/reload.
// Rebuilds the per-mission config directory and restarts the wrapper.
// If Async is true, queues the reload for claude's next idle and returns 202.
func (s *Server) handleReloadMission(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")

	var req ReloadMissionRequest
	if r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return newHTTPError(http.StatusBadRequest, "invalid request body: "+err.Error())
		}
	}

	resolvedID, err := s.db.ResolveMissionID(id)
	if err != nil {
		return newHTTPError(http.StatusNotFound, "mission not found: "+id)
	}

	missionRecord, err := s.db.GetMission(resolvedID)
	if err != nil {
		return newHTTPError(http.StatusInternalServerError, err.Error())
	}
	if missionRecord == nil {
		return newHTTPError(http.StatusNotFound, "mission not found: "+id)
	}

	if missionRecord.Status == "archived" {
		return newHTTPError(http.StatusBadRequest, "cannot reload archived mission")
	}

	// Check for old-format mission (no agent/ subdirectory)
	agentDirpath := config.GetMissionAgentDirpath(s.agencDirpath, resolvedID)
	if _, statErr := os.Stat(agentDirpath); os.IsNotExist(statErr) {
		return newHTTPError(http.StatusBadRequest, "mission uses old directory format; archive and create a new mission")
	}

	// No-pane recovery path can't honor a prompt (no respawn target). Reject
	// here for both sync and async — same reason, same error, fail fast.
	hasLivePane := missionRecord.TmuxPane != nil && *missionRecord.TmuxPane != ""
	if !hasLivePane && req.Prompt != "" {
		return newHTTPErrorf(http.StatusBadRequest,
			"--prompt requires a mission with a live tmux pane; mission %s has none — try 'agenc mission attach' to start it fresh",
			database.ShortID(resolvedID))
	}

	// Async path: queue the prompt, fire on claude-idle. Reject if a sync
	// reload is already in progress for this mission to avoid double-reload
	// chains. Latest-wins on queue collision (Store overwrites silently).
	if req.Async {
		if _, busy := s.reloadsInProgress.Load(resolvedID); busy {
			return newHTTPError(http.StatusConflict, "reload already in progress for mission "+database.ShortID(resolvedID))
		}
		s.pendingReloads.Store(resolvedID, req.Prompt)

		// If claude is already idle, fire immediately rather than waiting for
		// the next Stop event (which may never come).
		if state := s.queryWrapperClaudeState(resolvedID); state != nil && *state == "idle" {
			go s.fireQueuedReload(resolvedID)
		}

		writeJSON(w, http.StatusAccepted, map[string]string{"status": "queued"})
		return nil
	}

	// Sync path: reload immediately, blocking until done.
	release, ok := s.tryAcquireReloadLock(resolvedID)
	if !ok {
		return newHTTPError(http.StatusConflict, "reload already in progress for mission "+database.ShortID(resolvedID))
	}
	defer release()

	if hasLivePane {
		paneID := *missionRecord.TmuxPane
		if err := s.reloadMissionInPlace(missionRecord, paneID, req.Prompt); err != nil {
			return newHTTPErrorf(http.StatusInternalServerError, "failed to reload mission: %s", err.Error())
		}
	} else {
		// Non-tmux stale-state recovery: just stop the wrapper.
		if err := s.stopWrapper(resolvedID); err != nil {
			return newHTTPErrorf(http.StatusInternalServerError, "failed to stop wrapper: %s", err.Error())
		}
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "reloaded"})
	return nil
}

// handleClaudeIdle handles POST /missions/{id}/claude-idle. The wrapper
// invokes this when claude transitions to idle (Stop hook event). If a
// pending async reload exists for this mission, it fires now.
func (s *Server) handleClaudeIdle(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")

	resolvedID, err := s.db.ResolveMissionID(id)
	if err != nil {
		return newHTTPError(http.StatusNotFound, "mission not found: "+id)
	}

	if _, pending := s.pendingReloads.Load(resolvedID); pending {
		go s.fireQueuedReload(resolvedID)
	}

	w.WriteHeader(http.StatusNoContent)
	return nil
}

// handleStatusChanged handles POST /missions/{id}/status-changed. The wrapper
// invokes this when its Claude state changes, so a backend whose window titles
// carry status (Rex) can refresh the title. The request body is ignored: the
// server reads the live state from the wrapper itself.
//
// The reconcile runs in a goroutine and the 204 is written first. The wrapper
// may notify while still holding its stateMu, and the reconcile queries the
// wrapper's /status, which needs that lock; answering inline would make the
// two wait on each other until the query timed out.
func (s *Server) handleStatusChanged(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")

	resolvedID, err := s.db.ResolveMissionID(id)
	if err != nil {
		return newHTTPError(http.StatusNotFound, "mission not found: "+id)
	}

	if s.terminal.TitleCarriesStatus() {
		go s.reconcileTmuxWindowTitle(resolvedID)
	}

	w.WriteHeader(http.StatusNoContent)
	return nil
}

// fireQueuedReload pulls a pending async reload for the mission and executes
// the heavy reload path. Best-effort: if the pending entry has already been
// claimed (by a concurrent claude-idle notification or queue-time fast path),
// returns without action. If a sync reload acquires the lock first, drops the
// pending without firing.
func (s *Server) fireQueuedReload(missionID string) {
	promptVal, ok := s.pendingReloads.LoadAndDelete(missionID)
	if !ok {
		return
	}
	prompt, _ := promptVal.(string)

	missionRecord, err := s.db.GetMission(missionID)
	if err != nil || missionRecord == nil {
		s.logger.Printf("Pending reload: mission %s no longer exists, dropping", database.ShortID(missionID))
		return
	}

	if missionRecord.TmuxPane == nil || *missionRecord.TmuxPane == "" {
		s.logger.Printf("Pending reload: mission %s has no live pane, dropping", database.ShortID(missionID))
		return
	}

	release, ok := s.tryAcquireReloadLock(missionID)
	if !ok {
		s.logger.Printf("Pending reload: mission %s already reloading, dropping", database.ShortID(missionID))
		return
	}
	defer release()

	paneID := *missionRecord.TmuxPane
	if err := s.reloadMissionInPlace(missionRecord, paneID, prompt); err != nil {
		s.logger.Printf("Pending reload: mission %s reload failed: %v", database.ShortID(missionID), err)
	}
}

// AttachRequest is the JSON body for POST /missions/{id}/attach.
type AttachRequest struct {
	// TmuxSession is the name of the user's currently-attached tmux session —
	// the session the mission window should be linked into. The CLI sends this
	// directly (rather than a pane ID) because a mission's pane can be linked
	// into multiple sessions, making pane-ID-based resolution ambiguous.
	TmuxSession string `json:"tmux_session"`
	// CallingPane is the caller's own pane, sent when there is no tmux session
	// (under Rex, $REX_BLOCK). Used only when TmuxSession is empty: the session
	// is then SessionOfPane(CallingPane). Unambiguous under Rex, where a pane
	// lives in exactly one session.
	CallingPane string `json:"calling_pane"`
	NoFocus     bool   `json:"no_focus"`
}

// AttachResponse is the JSON body POST /missions/{id}/attach answers with.
type AttachResponse struct {
	Status string `json:"status"`
	// TerminalSessionID and TerminalWindowID say where the attached mission's
	// window now is in the caller's session, so a Rex caller can switch its
	// app to that tab. Set only on a backend that can report it (Rex); empty
	// under tmux. Same rule as MissionResponse's fields for create.
	TerminalSessionID string `json:"terminal_session_id,omitempty"`
	TerminalWindowID  string `json:"terminal_window_id,omitempty"`
	// TerminalTabIndex is that window's place in the session's tab order,
	// counted from 1; 0 when the backend cannot say.
	TerminalTabIndex int `json:"terminal_tab_index,omitempty"`
}

// handleAttachMission handles POST /missions/{id}/attach.
// Ensures the mission's wrapper is running in the pool (lazy start), then links
// the pool window into the caller's tmux session.
func (s *Server) handleAttachMission(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")

	var req AttachRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return newHTTPError(http.StatusBadRequest, "invalid request body: "+err.Error())
	}
	tmuxSession, err := s.resolveRequiredCallerSession(req.TmuxSession, req.CallingPane)
	if err != nil {
		return err
	}

	resolvedID, err := s.db.ResolveMissionID(id)
	if err != nil {
		return newHTTPError(http.StatusNotFound, "mission not found: "+id)
	}

	missionRecord, err := s.db.GetMission(resolvedID)
	if err != nil {
		return newHTTPError(http.StatusInternalServerError, err.Error())
	}
	if missionRecord == nil {
		return newHTTPError(http.StatusNotFound, "mission not found: "+id)
	}

	// Auto-unarchive if needed
	if missionRecord.Status == "archived" {
		if err := s.db.UnarchiveMission(resolvedID); err != nil {
			return newHTTPErrorf(http.StatusInternalServerError, "failed to unarchive mission: %s", err.Error())
		}
		s.logger.Printf("Auto-unarchived mission %s during attach", database.ShortID(resolvedID))
	}

	// Enforce attached-mission cap. Re-attach of an already-attached mission is
	// a no-op (willAttach=false) and passes regardless of the cap; a fresh
	// attach (mission currently pool-only) counts against the limit.
	willAttach := !s.isMissionAttachedToNonPool(missionRecord)
	if err := checkAttachedMissionLimit(s.getConfig(), s.countAttachedToNonPool(), willAttach); err != nil {
		return err
	}

	// Lazy start: ensure wrapper is running in the pool
	if err := s.ensureWrapperInPool(missionRecord, false); err != nil {
		return newHTTPErrorf(http.StatusInternalServerError, "failed to start wrapper: %s", err.Error())
	}

	// Refresh the mission record to get the current pane ID (ensureWrapperInPool
	// may have created a new pool window and stored a new pane ID).
	missionRecord, err = s.db.GetMission(resolvedID)
	if err != nil || missionRecord == nil {
		return newHTTPError(http.StatusInternalServerError, "failed to refresh mission after ensuring wrapper")
	}
	if missionRecord.TmuxPane == nil || *missionRecord.TmuxPane == "" {
		return newHTTPError(http.StatusInternalServerError, "mission has no tmux pane after ensuring wrapper")
	}
	paneID := *missionRecord.TmuxPane

	// Link the pool window into the caller's session if not already there.
	if !s.terminal.PaneInSession(paneID, tmuxSession) {
		if err := s.terminal.ShowWindow(paneID, tmuxSession, !req.NoFocus); err != nil {
			return newHTTPErrorf(http.StatusInternalServerError, "failed to link window: %s", err.Error())
		}
	} else if !req.NoFocus {
		s.terminal.FocusWindow(paneID, tmuxSession)
	}
	s.reconcileTmuxWindowTitle(resolvedID)

	s.logger.Printf("Attached mission %s to session %s", database.ShortID(resolvedID), tmuxSession)
	// The window is in the caller's session by now, either just shown or
	// already there, so its location is the one to report.
	resp := AttachResponse{Status: "attached"}
	resp.TerminalSessionID, resp.TerminalWindowID, resp.TerminalTabIndex = s.terminalLocation(missionRecord)
	writeJSON(w, http.StatusOK, resp)
	return nil
}

// DetachRequest is the JSON body for POST /missions/{id}/detach.
type DetachRequest struct {
	// TmuxSession is the name of the user's currently-attached tmux session.
	// The CLI sends this directly (rather than a pane ID) because a mission's
	// window can be linked into multiple sessions at once: when the caller's
	// own session holds the window, that is the session to unlink from, rather
	// than whichever one tmux happens to list first. When the caller's session
	// does not hold the window, the handler falls back to unlinking it from
	// every session it does live in — see resolveUnlinkTargets.
	TmuxSession string `json:"tmux_session"`
	// CallingPane is the caller's own pane, sent when there is no tmux session
	// (under Rex, $REX_BLOCK); see AttachRequest.CallingPane.
	CallingPane string `json:"calling_pane"`
}

// handleDetachMission handles POST /missions/{id}/detach.
// Unlinks the mission's window from the caller's tmux session, or — when the
// window is not in the caller's session — from every session it is linked
// into. The wrapper keeps running in the pool. A mission already pool-only is a
// no-op, except for a caller in the pool itself, who gets a 409 saying so. When
// the terminal cannot say which sessions show the window, that is an error,
// unless no terminal server is running: then no session can be showing it.
func (s *Server) handleDetachMission(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")

	var req DetachRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return newHTTPError(http.StatusBadRequest, "invalid request body: "+err.Error())
	}
	tmuxSession, err := s.resolveRequiredCallerSession(req.TmuxSession, req.CallingPane)
	if err != nil {
		return err
	}

	resolvedID, err := s.db.ResolveMissionID(id)
	if err != nil {
		return newHTTPError(http.StatusNotFound, "mission not found: "+id)
	}

	missionRecord, err := s.db.GetMission(resolvedID)
	if err != nil {
		return newHTTPError(http.StatusInternalServerError, err.Error())
	}
	if missionRecord == nil {
		return newHTTPError(http.StatusNotFound, "mission not found: "+id)
	}
	// Detach is idempotent: a mission with no pane (headless spawn, or a window
	// that is already gone) is by definition not linked into any user session,
	// so the postcondition already holds and there is nothing to unlink.
	if missionRecord.TmuxPane == nil || *missionRecord.TmuxPane == "" {
		s.logger.Printf("Mission %s has no tmux pane; detach is a no-op", database.ShortID(resolvedID))
		writeJSON(w, http.StatusOK, map[string]string{"status": "detached"})
		return nil
	}
	paneID := *missionRecord.TmuxPane

	paneSessions, linksErr := s.terminal.LinkedSessions()
	unlinkTargets := resolveUnlinkTargets(tmuxSession, paneSessions[paneID])
	if len(unlinkTargets) == 0 {
		if linksErr != nil && !errors.Is(linksErr, terminal.ErrNoServer) {
			return newHTTPErrorf(http.StatusInternalServerError, "could not ask the terminal which sessions show this mission, so it may still be attached: %v", linksErr)
		}
		// No session but the pool shows the window, so a caller whose session
		// holds it is in the pool and sees the tab stay put: say why rather
		// than succeed silently.
		if linksErr == nil && s.terminal.PaneInSession(paneID, tmuxSession) {
			return newHTTPErrorf(http.StatusConflict, "this mission is already in the pool session '%s', so there is nothing to detach; attach it from a session of your own first", tmuxSession)
		}
		s.logger.Printf("Mission %s is linked into no session outside the pool; detach is a no-op", database.ShortID(resolvedID))
		writeJSON(w, http.StatusOK, map[string]string{"status": "detached"})
		return nil
	}

	var unlinkFailures []string
	for _, unlinkTarget := range unlinkTargets {
		if err := s.terminal.HideWindow(paneID, unlinkTarget); err != nil {
			unlinkFailures = append(unlinkFailures, fmt.Sprintf("'%s': %s", unlinkTarget, err.Error()))
		}
	}
	if len(unlinkFailures) > 0 {
		return newHTTPErrorf(http.StatusInternalServerError, "failed to unlink window from tmux session(s) %s", strings.Join(unlinkFailures, "; "))
	}

	// Clean up any side shell panes the user created (via tmux split-window)
	// so they don't linger in the pool after detach.
	s.terminal.KillOtherPanesInWindow(paneID)

	s.logger.Printf("Detached mission %s from tmux session(s) %s", database.ShortID(resolvedID), strings.Join(unlinkTargets, ", "))
	writeJSON(w, http.StatusOK, map[string]string{"status": "detached"})
	return nil
}

// SendKeysRequest is the JSON body for POST /missions/{id}/send-keys.
type SendKeysRequest struct {
	Keys []string `json:"keys"`
}

// runningMissionPane resolves id to a live mission's pane for an action on it
// (action completes "cannot <action> archived mission"), returning the pane ID
// and the mission's short ID. Failures are HTTP errors: 404 for an unknown
// mission, 400 for an archived or not-running one, 500 for a stale pane.
func (s *Server) runningMissionPane(id, action string) (paneID, shortID string, err error) {
	resolvedID, err := s.db.ResolveMissionID(id)
	if err != nil {
		return "", "", newHTTPError(http.StatusNotFound, "mission not found: "+id)
	}

	missionRecord, err := s.db.GetMission(resolvedID)
	if err != nil {
		return "", "", newHTTPError(http.StatusInternalServerError, err.Error())
	}
	if missionRecord == nil {
		return "", "", newHTTPError(http.StatusNotFound, "mission not found: "+id)
	}

	shortID = database.ShortID(resolvedID)

	if missionRecord.Status == "archived" {
		return "", "", newHTTPErrorf(http.StatusBadRequest,
			"cannot %s archived mission %s — unarchive it with: agenc mission unarchive %s",
			action, shortID, shortID)
	}
	if missionRecord.TmuxPane == nil || *missionRecord.TmuxPane == "" {
		return "", "", newHTTPErrorf(http.StatusBadRequest,
			"mission %s is not running — start it with: agenc mission attach %s",
			shortID, shortID)
	}

	paneID = *missionRecord.TmuxPane
	if !s.terminal.PaneExists(paneID) {
		return "", "", newHTTPErrorf(http.StatusInternalServerError,
			"mission %s has a stale pane reference — try: agenc mission reload %s",
			shortID, shortID)
	}
	return paneID, shortID, nil
}

// handleSendKeys handles POST /missions/{id}/send-keys.
// Sends keystrokes to a running mission's tmux pane via tmux send-keys.
func (s *Server) handleSendKeys(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")

	var req SendKeysRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return newHTTPError(http.StatusBadRequest, "invalid request body: "+err.Error())
	}
	if len(req.Keys) == 0 {
		return newHTTPError(http.StatusBadRequest, "keys is required and must not be empty")
	}

	paneID, shortID, err := s.runningMissionPane(id, "send keys to")
	if err != nil {
		return err
	}

	if err := s.terminal.SendKeys(paneID, req.Keys); err != nil {
		if errors.Is(err, terminal.ErrUnsupportedKey) {
			return newHTTPErrorf(http.StatusBadRequest, "%s", err.Error())
		}
		return newHTTPErrorf(http.StatusInternalServerError, "%s", err.Error())
	}

	s.logger.Printf("Sent %d key(s) to mission %s (pane %s)", len(req.Keys), shortID, paneID)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	return nil
}

// maxPasteBodyBytes caps a paste request body. A draft is text a person typed
// in an editor; 1 MiB is far beyond any real one (a long essay is ~10 KiB) and
// small enough that a runaway or hostile client cannot make the server buffer
// and hand rex an unbounded payload. JSON escaping can inflate text up to 6x, so
// the cap bounds the body, and the text within it is smaller still.
const maxPasteBodyBytes = 1 << 20

// PasteRequest is the JSON body for POST /missions/{id}/paste.
type PasteRequest struct {
	Text string `json:"text"`
}

// handlePaste handles POST /missions/{id}/paste.
// Pastes text into a running mission's pane through the backend's Paster. It
// answers 501 when the backend has none (tmux pastes through the CLI).
func (s *Server) handlePaste(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")

	paster, ok := s.terminal.(terminal.Paster)
	if !ok {
		return newHTTPErrorf(http.StatusNotImplemented, "the %s terminal backend does not support paste", s.terminal.Name())
	}

	var req PasteRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxPasteBodyBytes)).Decode(&req); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return newHTTPErrorf(http.StatusRequestEntityTooLarge, "paste body exceeds %d bytes", maxPasteBodyBytes)
		}
		return newHTTPError(http.StatusBadRequest, "invalid request body: "+err.Error())
	}
	if req.Text == "" {
		return newHTTPError(http.StatusBadRequest, "text is required and must not be empty")
	}

	paneID, shortID, err := s.runningMissionPane(id, "paste into")
	if err != nil {
		return err
	}

	if err := paster.Paste(paneID, req.Text); err != nil {
		return newHTTPErrorf(http.StatusInternalServerError, "%s", err.Error())
	}

	s.logger.Printf("Pasted %d byte(s) into mission %s (pane %s)", len(req.Text), shortID, paneID)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	return nil
}

// ensureWrapperInPool checks if the mission's wrapper is running in the pool.
// If not, it spawns a new wrapper in a pool window. This is the "lazy start"
// mechanism — wrappers are only started when someone attaches.
func (s *Server) ensureWrapperInPool(missionRecord *database.Mission, unattended bool) error {
	// Check if the wrapper is already running
	pidFilepath := config.GetMissionPIDFilepath(s.agencDirpath, missionRecord.ID)
	pid, err := ReadPID(pidFilepath)
	if err == nil && IsProcessRunning(pid) {
		// Wrapper is already running — ensure pool window exists too
		paneID := ""
		if missionRecord.TmuxPane != nil {
			paneID = *missionRecord.TmuxPane
		}
		if paneID != "" && s.terminal.PaneExists(paneID) {
			return nil
		}
		// Wrapper running but no pool window (orphan from before pool existed).
		// We can't adopt it into the pool, so just return — the link-window will
		// fail and the caller will see the error.
		return nil
	}

	// Wrapper not running — spawn it in the pool. unattended is the caller's
	// call: attach passes false (a person is attaching), stash restore passes
	// true for a mission it will not show in any session.
	resumeCmd, err := s.buildWrapperResumeCmd(missionRecord.ID, "", unattended)
	if err != nil {
		return err
	}
	paneID, err := s.terminal.CreatePoolWindow(database.ShortID(missionRecord.ID), resumeCmd)
	if err != nil {
		return fmt.Errorf("failed to create pool window: %w", err)
	}

	// Store the pane ID (don't reconcile title here — the caller links the
	// window by name after this returns, and reconciliation renames it).
	if err := s.db.SetTmuxPane(missionRecord.ID, paneID); err != nil {
		s.logger.Printf("Warning: failed to store pane ID for mission %s: %v", database.ShortID(missionRecord.ID), err)
	}

	s.logger.Printf("Started wrapper in pool pane %s for mission %s", paneID, database.ShortID(missionRecord.ID))
	return nil
}

// handleArchiveMission handles POST /missions/{id}/archive.
// Stops the wrapper, cleans up the pool window, and marks the mission archived.
func (s *Server) handleArchiveMission(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")

	resolvedID, err := s.db.ResolveMissionID(id)
	if err != nil {
		return newHTTPError(http.StatusNotFound, "mission not found: "+id)
	}

	missionRecord, err := s.db.GetMission(resolvedID)
	if err != nil {
		return newHTTPError(http.StatusInternalServerError, err.Error())
	}
	if missionRecord == nil {
		return newHTTPError(http.StatusNotFound, "mission not found: "+id)
	}

	if missionRecord.Status == "archived" {
		writeJSON(w, http.StatusOK, map[string]string{"status": "archived"})
		return nil
	}

	// Stop wrapper and clean up pool window
	if err := s.stopWrapper(resolvedID); err != nil {
		s.logger.Printf("Warning: failed to stop wrapper for mission %s: %v", id, err)
	}
	if missionRecord.TmuxPane != nil {
		_ = s.terminal.DestroyWindow(*missionRecord.TmuxPane)
	}

	if err := s.db.ArchiveMission(resolvedID); err != nil {
		return newHTTPErrorf(http.StatusInternalServerError, "failed to archive mission: %s", err.Error())
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "archived"})
	return nil
}

// handleUnarchiveMission handles POST /missions/{id}/unarchive.
// Sets the mission status back to active.
func (s *Server) handleUnarchiveMission(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")

	resolvedID, err := s.db.ResolveMissionID(id)
	if err != nil {
		return newHTTPError(http.StatusNotFound, "mission not found: "+id)
	}

	if err := s.db.UnarchiveMission(resolvedID); err != nil {
		return newHTTPErrorf(http.StatusInternalServerError, "failed to unarchive mission: %s", err.Error())
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "active"})
	return nil
}

// UpdateMissionRequest is the JSON body for PATCH /missions/{id}.
// All fields are optional; only non-nil fields are applied.
type UpdateMissionRequest struct {
	ConfigCommit *string `json:"config_commit,omitempty"`
	SessionName  *string `json:"session_name,omitempty"`
	Prompt       *string `json:"prompt,omitempty"`
}

// handleUpdateMission handles PATCH /missions/{id}.
// Updates specific mission fields without replacing the whole record.
func (s *Server) handleUpdateMission(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")

	var req UpdateMissionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return newHTTPError(http.StatusBadRequest, "invalid request body: "+err.Error())
	}

	resolvedID, err := s.db.ResolveMissionID(id)
	if err != nil {
		return newHTTPError(http.StatusNotFound, "mission not found: "+id)
	}

	if req.ConfigCommit != nil {
		if err := s.db.UpdateMissionConfigCommit(resolvedID, *req.ConfigCommit); err != nil {
			return newHTTPErrorf(http.StatusInternalServerError, "failed to update config_commit: %s", err.Error())
		}
	}
	if req.SessionName != nil {
		if err := s.db.UpdateMissionSessionName(resolvedID, *req.SessionName); err != nil {
			return newHTTPErrorf(http.StatusInternalServerError, "failed to update session_name: %s", err.Error())
		}
	}
	if req.Prompt != nil {
		if err := s.db.UpdateMissionPrompt(resolvedID, *req.Prompt); err != nil {
			return newHTTPErrorf(http.StatusInternalServerError, "failed to update prompt: %s", err.Error())
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
	return nil
}

// HeartbeatRequest is the optional JSON body for the heartbeat endpoint.
type HeartbeatRequest struct {
	PaneID           string `json:"pane_id"`
	LastUserPromptAt string `json:"last_user_prompt_at"`
}

// handleHeartbeat handles POST /missions/{id}/heartbeat.
// Updates the mission's last_heartbeat timestamp and, if a pane_id is provided,
// stores it as the mission's current tmux pane.
func (s *Server) handleHeartbeat(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")

	resolvedID, err := s.db.ResolveMissionID(id)
	if err != nil {
		return newHTTPError(http.StatusNotFound, "mission not found: "+id)
	}

	if err := s.db.UpdateHeartbeat(resolvedID); err != nil {
		return newHTTPErrorf(http.StatusInternalServerError, "failed to update heartbeat: %s", err.Error())
	}

	// Decode optional pane_id from the request body. Old wrappers and headless
	// missions may send an empty body, so decode errors are ignored.
	var req HeartbeatRequest
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	if req.PaneID != "" {
		if err := s.db.SetTmuxPane(resolvedID, req.PaneID); err != nil {
			return newHTTPErrorf(http.StatusInternalServerError, "failed to set tmux pane: %s", err.Error())
		}
	}

	if req.LastUserPromptAt != "" {
		if err := s.db.SetLastUserPromptAt(resolvedID, req.LastUserPromptAt); err != nil {
			return newHTTPErrorf(http.StatusInternalServerError, "failed to set last_user_prompt_at: %s", err.Error())
		}
	}

	w.WriteHeader(http.StatusNoContent)
	return nil
}

// handleRecordPrompt handles POST /missions/{id}/prompt.
// Increments the prompt count for the mission.
func (s *Server) handleRecordPrompt(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")

	resolvedID, err := s.db.ResolveMissionID(id)
	if err != nil {
		return newHTTPError(http.StatusNotFound, "mission not found: "+id)
	}

	if err := s.db.IncrementPromptCount(resolvedID); err != nil {
		return newHTTPErrorf(http.StatusInternalServerError, "failed to increment prompt_count: %s", err.Error())
	}

	if err := s.db.UpdateLastUserPromptAt(resolvedID); err != nil {
		return newHTTPErrorf(http.StatusInternalServerError, "failed to update last_user_prompt_at: %s", err.Error())
	}

	w.WriteHeader(http.StatusNoContent)
	return nil
}

// reloadMissionInPlace performs an in-place reload: the terminal backend
// restarts the mission's pane with a fresh wrapper, stopping the old wrapper
// first. When prompt is non-empty, it is threaded through the resume command
// and fed to Claude's `-c` resume as an initial follow-up message. If the
// backend hands back a different pane ID, it is persisted so the mission stays
// joined to its window.
func (s *Server) reloadMissionInPlace(missionRecord *database.Mission, paneID string, prompt string) error {
	// A reload has no person behind it. Whether the mission was started
	// headless is stored, and drives the idle timeout, but this flag only
	// decides how the wrapper handles a startup failure (wait for Enter vs
	// exit), so the reload still infers it from whether anyone can see the
	// pane: one that no user session shows is unattended. If the backend
	// cannot say, linkedPaneSessions is empty and the pane counts as
	// unattended too, which costs only the pause; the error still reaches
	// wrapper.log.
	unattended := len(s.linkedPaneSessions()[paneID]) == 0
	resumeCommand, err := s.buildWrapperResumeCmd(missionRecord.ID, prompt, unattended)
	if err != nil {
		return err
	}

	newPaneID, err := s.terminal.RespawnPane(paneID, resumeCommand, func() error {
		if err := s.stopWrapper(missionRecord.ID); err != nil {
			return fmt.Errorf("failed to stop wrapper: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}

	if newPaneID != paneID {
		if err := s.db.SetTmuxPane(missionRecord.ID, newPaneID); err != nil {
			s.logger.Printf("Warning: failed to store new pane ID %s for mission %s: %v", newPaneID, database.ShortID(missionRecord.ID), err)
		}
	}
	return nil
}

// tmuxEnvPrefix returns a shell export prefix for commands executed in tmux
// panes. When running with a non-default AGENC_DIRPATH (e.g. test environments),
// tmux panes don't inherit the server's environment, so we must explicitly
// export AGENC_DIRPATH (and AGENC_TEST_ENV when applicable) into the pane's shell.
// If CLAUDE_CONFIG_DIR is set in the server's environment, it is also forwarded
// so that the wrapper and any spawned Claude process see the same config dir.
// Returns "" for the default installation (no prefix needed).
func (s *Server) tmuxEnvPrefix() string {
	if config.GetNamespaceSuffix(s.agencDirpath) == "" {
		return ""
	}
	prefix := fmt.Sprintf("export AGENC_DIRPATH='%s'", s.agencDirpath)
	if config.IsTestEnv() {
		prefix += " AGENC_TEST_ENV=1"
	}
	if cd := os.Getenv("CLAUDE_CONFIG_DIR"); cd != "" {
		prefix += fmt.Sprintf(" CLAUDE_CONFIG_DIR='%s'", cd)
	}
	return prefix + "; "
}

// buildWrapperResumeCmd constructs the shell command to resume a mission wrapper.
// This is the single source of truth for the resume command format, used by
// spawnWrapper, ensureWrapperInPool, and reloadMissionInPlace.
//
// It first resolves claude (preflightClaude), so no caller can create or
// respawn a window whose wrapper is bound to fail, and then hands the wrapper
// the exact path it resolved through AGENC_CLAUDE_BIN, which the wrapper takes
// as its pin and unsets, so the pin stays private to the wrapper. The check
// and the run therefore agree by construction: a pool window takes its environment from the terminal
// backend, not from the daemon (a Rex block's PATH is built from the system
// login PATH and the Rex server's PATH, never the AgenC server's), so letting
// the wrapper resolve claude again could find a different binary or none.
// unattended adds --unattended, which tells the wrapper nobody is watching: on
// a startup failure it logs and exits instead of waiting for Enter.
func (s *Server) buildWrapperResumeCmd(missionID string, prompt string, unattended bool) (string, error) {
	claudePath, err := s.preflightClaude()
	if err != nil {
		return "", err
	}
	agencBinpath, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("failed to resolve agenc binary path: %w", err)
	}
	// exec makes the wrapper the pane's own process. Without it, /bin/sh does
	// not exec the last command after an "export ...;" prefix, so the pane's
	// PID is the shell's and pane reconciliation can never match it to the
	// wrapper. The AGENC_CLAUDE_BIN export means there is always such a prefix.
	resumeCmd := fmt.Sprintf("%s%sexec '%s' mission resume --run-wrapper %s", claudeBinEnvPrefix(claudePath), s.tmuxEnvPrefix(), agencBinpath, missionID)
	if unattended {
		resumeCmd += " --" + UnattendedFlagName
	}
	if prompt != "" {
		resumeCmd += " --prompt " + shellSingleQuote(prompt)
	}
	return resumeCmd, nil
}

// resolveClaudeBinary is claudebin.Resolve, a variable so this package's
// tests do not depend on whether claude is installed where they run.
var resolveClaudeBinary = claudebin.Resolve

// UnattendedFlagName is the 'mission resume' flag that tells the wrapper
// nobody watches its window. cmd registers the flag under this name.
const UnattendedFlagName = "unattended"

// preflightClaude resolves the claude binary from the server's config
// claudeBinary and the server's own environment, and returns its absolute
// path. buildWrapperResumeCmd hands that path to the wrapper, so what this
// checks is what the wrapper runs. It first waits for shell PATH resolution,
// because that rewrites the server's PATH and a mission started in the first
// seconds after a server start must not be judged, or run, with the inherited
// one. The error is the resolver's, which names what was searched and how to
// fix it.
func (s *Server) preflightClaude() (string, error) {
	s.waitForShellPATH()
	res, err := resolveClaudeBinary(s.getConfig().ClaudeBinary)
	if err != nil {
		return "", err
	}
	return res.Path, nil
}

// claudeBinEnvPrefix exports claudePath as the wrapper's AGENC_CLAUDE_BIN,
// single-quoted for the shell. It replaces any value the terminal backend's
// environment carries.
func claudeBinEnvPrefix(claudePath string) string {
	return "export " + claudebin.EnvVar + "=" + shellSingleQuote(claudePath) + "; "
}

// shellSingleQuote single-quotes s for a POSIX shell.
func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
