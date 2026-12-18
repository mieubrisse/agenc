package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mieubrisse/stacktrace"

	"github.com/odyssey/agenc/internal/database"
	"github.com/odyssey/agenc/internal/sleep"
)

// Client is an HTTP client that connects to the AgenC server via unix socket.
type Client struct {
	httpClient *http.Client
	baseURL    string
}

// NewClient creates a new client that connects to the server at the given socket path.
func NewClient(socketPath string) *Client {
	return &Client{
		httpClient: &http.Client{
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return net.DialTimeout("unix", socketPath, 5*time.Second)
				},
			},
			Timeout: 30 * time.Second,
		},
		// The host doesn't matter for unix sockets, but HTTP requires one
		baseURL: "http://agenc",
	}
}

// Get sends a GET request and decodes the response into result.
func (c *Client) Get(path string, result any) error {
	resp, err := c.httpClient.Get(c.baseURL + path)
	if err != nil {
		return stacktrace.Propagate(err, "failed to connect to server")
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return c.decodeError(resp)
	}

	if result != nil {
		if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
			return stacktrace.Propagate(err, "failed to decode server response")
		}
	}

	return nil
}

// Post sends a POST request with a JSON body and decodes the response into result.
func (c *Client) Post(path string, body any, result any) error {
	var bodyReader io.Reader
	if body != nil {
		pr, pw := io.Pipe()
		go func() {
			pw.CloseWithError(json.NewEncoder(pw).Encode(body))
		}()
		bodyReader = pr
	}

	resp, err := c.httpClient.Post(c.baseURL+path, "application/json", bodyReader)
	if err != nil {
		return stacktrace.Propagate(err, "failed to connect to server")
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return c.decodeError(resp)
	}

	if result != nil {
		if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
			return stacktrace.Propagate(err, "failed to decode server response")
		}
	}

	return nil
}

// Delete sends a DELETE request.
func (c *Client) Delete(path string) error {
	req, err := http.NewRequest(http.MethodDelete, c.baseURL+path, nil)
	if err != nil {
		return stacktrace.Propagate(err, "failed to create request")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return stacktrace.Propagate(err, "failed to connect to server")
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return c.decodeError(resp)
	}

	return nil
}

// Patch sends a PATCH request with a JSON body and decodes the response into result.
func (c *Client) Patch(path string, body any, result any) error {
	var bodyReader io.Reader
	if body != nil {
		pr, pw := io.Pipe()
		go func() {
			pw.CloseWithError(json.NewEncoder(pw).Encode(body))
		}()
		bodyReader = pr
	}

	req, err := http.NewRequest(http.MethodPatch, c.baseURL+path, bodyReader)
	if err != nil {
		return stacktrace.Propagate(err, "failed to create request")
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return stacktrace.Propagate(err, "failed to connect to server")
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return c.decodeError(resp)
	}

	if result != nil {
		if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
			return stacktrace.Propagate(err, "failed to decode server response")
		}
	}

	return nil
}

// GetRaw sends a GET request and returns the raw response body as bytes.
// Unlike Get, it does not JSON-decode the response.
func (c *Client) GetRaw(path string) ([]byte, error) {
	resp, err := c.httpClient.Get(c.baseURL + path)
	if err != nil {
		return nil, stacktrace.Propagate(err, "failed to connect to server")
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return nil, c.decodeError(resp)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, stacktrace.Propagate(err, "failed to read response body")
	}

	return body, nil
}

// Put sends a PUT request with a JSON body and decodes the response into result.
func (c *Client) Put(path string, body any, result any) error {
	var bodyReader io.Reader
	if body != nil {
		pr, pw := io.Pipe()
		go func() {
			pw.CloseWithError(json.NewEncoder(pw).Encode(body))
		}()
		bodyReader = pr
	}

	req, err := http.NewRequest(http.MethodPut, c.baseURL+path, bodyReader)
	if err != nil {
		return stacktrace.Propagate(err, "failed to create request")
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return stacktrace.Propagate(err, "failed to connect to server")
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return c.decodeError(resp)
	}

	if result != nil {
		if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
			return stacktrace.Propagate(err, "failed to decode server response")
		}
	}

	return nil
}

// ============================================================================
// High-level mission API methods
// ============================================================================

// ListMissionsRequest holds parameters for the ListMissions client call.
type ListMissionsRequest struct {
	IncludeArchived bool
	Source          string
	SourceID        string
	Since           *time.Time
	Until           *time.Time
	// ShownWithPane, when set, keeps only missions shown in the session that
	// shows this pane (a Rex block ID); the server resolves the session.
	ShownWithPane string
}

// ListMissions fetches missions from the server with optional filtering.
func (c *Client) ListMissions(req ListMissionsRequest) ([]*database.Mission, error) {
	path := "/missions"
	var params []string
	if req.IncludeArchived {
		params = append(params, "include_archived=true")
	}
	if req.Source != "" {
		params = append(params, "source="+req.Source)
	}
	if req.SourceID != "" {
		params = append(params, "source_id="+req.SourceID)
	}
	if req.Since != nil {
		params = append(params, "since="+req.Since.UTC().Format(time.RFC3339))
	}
	if req.Until != nil {
		params = append(params, "until="+req.Until.UTC().Format(time.RFC3339))
	}
	if req.ShownWithPane != "" {
		params = append(params, "shown_with_pane="+url.QueryEscape(req.ShownWithPane))
	}
	if len(params) > 0 {
		path += "?" + strings.Join(params, "&")
	}

	var responses []MissionResponse
	if err := c.Get(path, &responses); err != nil {
		return nil, err
	}

	missions := make([]*database.Mission, len(responses))
	for i := range responses {
		missions[i] = responses[i].ToMission()
	}
	return missions, nil
}

// GetMission fetches a single mission by ID (supports short ID resolution).
func (c *Client) GetMission(id string) (*database.Mission, error) {
	var resp MissionResponse
	if err := c.Get("/missions/"+id, &resp); err != nil {
		return nil, err
	}
	return resp.ToMission(), nil
}

// ResolveMissionID resolves a short ID or full UUID to the full mission ID.
func (c *Client) ResolveMissionID(id string) (string, error) {
	mission, err := c.GetMission(id)
	if err != nil {
		return "", err
	}
	return mission.ID, nil
}

// StopMission stops a mission's wrapper process via the server.
func (c *Client) StopMission(id string) error {
	return c.Post("/missions/"+id+"/stop", nil, nil)
}

// DeleteMission permanently removes a mission via the server.
func (c *Client) DeleteMission(id string) error {
	return c.Delete("/missions/" + id)
}

// ArchiveMission stops and archives a mission via the server.
func (c *Client) ArchiveMission(id string) error {
	return c.Post("/missions/"+id+"/archive", nil, nil)
}

// UnarchiveMission sets a mission back to active via the server.
func (c *Client) UnarchiveMission(id string) error {
	return c.Post("/missions/"+id+"/unarchive", nil, nil)
}

// UpdateMission updates specific fields on a mission via the server.
func (c *Client) UpdateMission(id string, update UpdateMissionRequest) error {
	return c.Patch("/missions/"+id, update, nil)
}

// Heartbeat updates a mission's last_heartbeat timestamp. If paneID is
// non-empty, the server also stores it as the mission's current tmux pane.
// If lastUserPromptAt is non-empty, the server also updates that timestamp.
func (c *Client) Heartbeat(id string, paneID string, lastUserPromptAt string) error {
	body := map[string]string{}
	if paneID != "" {
		body["pane_id"] = paneID
	}
	if lastUserPromptAt != "" {
		body["last_user_prompt_at"] = lastUserPromptAt
	}
	return c.Post("/missions/"+id+"/heartbeat", body, nil)
}

// RecordPrompt increments prompt_count for a mission.
func (c *Client) RecordPrompt(id string) error {
	return c.Post("/missions/"+id+"/prompt", nil, nil)
}

// ReloadMission reloads a mission's wrapper via the server. When prompt is
// non-empty, it is appended to the resume command and fed to Claude's `-c`
// resume as an initial follow-up message. When async is true, the server
// queues the reload to fire on claude's next idle and returns 202; otherwise
// it reloads immediately.
func (c *Client) ReloadMission(id string, prompt string, async bool) error {
	body := ReloadMissionRequest{Prompt: prompt, Async: async}
	return c.Post("/missions/"+id+"/reload", body, nil)
}

// NotifyClaudeIdle tells the server that claude has just become idle for a
// mission. Used by the wrapper to drive async-queued reloads. Best-effort:
// the server fires any pending reload for the mission on this signal.
func (c *Client) NotifyClaudeIdle(id string) error {
	return c.Post("/missions/"+id+"/claude-idle", nil, nil)
}

// NotifyStatusChanged tells the server that the mission's Claude state has
// changed, so a backend whose titles carry status can refresh them. The body
// is empty: the server reads the live state from the wrapper. Best-effort.
func (c *Client) NotifyStatusChanged(id string) error {
	return c.Post("/missions/"+id+"/status-changed", nil, nil)
}

// AttachMission ensures the mission's wrapper is running in the pool and links
// the pool window into the caller's session. Under tmux the caller supplies the
// session the user is currently attached to — pane-ID-based resolution is not
// used there because a mission's pane can be linked into multiple sessions.
// With no tmux session, the caller supplies its own pane (callingPane, the Rex
// block) and the server resolves its session.
func (c *Client) AttachMission(id string, tmuxSession string, callingPane string, noFocus bool) error {
	_, err := c.AttachMissionResponse(id, tmuxSession, callingPane, noFocus)
	return err
}

// AttachMissionResponse is AttachMission returning the decoded response,
// which says where the window landed on a backend that can report it.
func (c *Client) AttachMissionResponse(id string, tmuxSession string, callingPane string, noFocus bool) (*AttachResponse, error) {
	body := AttachRequest{TmuxSession: tmuxSession, CallingPane: callingPane, NoFocus: noFocus}
	var resp AttachResponse
	if err := c.Post("/missions/"+id+"/attach", body, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// DetachMission unlinks the mission's pool window from the caller's session.
// The wrapper keeps running in the pool. Same session-resolution rules as
// AttachMission.
func (c *Client) DetachMission(id string, tmuxSession string, callingPane string) error {
	body := DetachRequest{TmuxSession: tmuxSession, CallingPane: callingPane}
	return c.Post("/missions/"+id+"/detach", body, nil)
}

// SendKeys sends keystrokes to a running mission's tmux pane.
func (c *Client) SendKeys(id string, keys []string) error {
	body := SendKeysRequest{Keys: keys}
	return c.Post("/missions/"+id+"/send-keys", body, nil)
}

// PasteToMission pastes text into a running mission's pane as one bracketed
// paste. The server answers 501 when its terminal backend cannot paste.
func (c *Client) PasteToMission(id, text string) error {
	return c.Post("/missions/"+id+"/paste", PasteRequest{Text: text}, nil)
}

// CreateMission creates a new mission via the server.
func (c *Client) CreateMission(req CreateMissionRequest) (*database.Mission, error) {
	resp, err := c.CreateMissionResponse(req)
	if err != nil {
		return nil, err
	}
	return resp.ToMission(), nil
}

// CreateMissionResponse creates a new mission and returns the server's full
// response, including where the mission's window landed.
func (c *Client) CreateMissionResponse(req CreateMissionRequest) (*MissionResponse, error) {
	var resp MissionResponse
	if err := c.Post("/missions", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// SearchMissions searches missions by FTS query and returns ranked results.
func (c *Client) SearchMissions(query string, limit int) ([]SearchMissionsResponse, error) {
	var results []SearchMissionsResponse
	path := fmt.Sprintf("/missions/search?q=%s&limit=%d", url.QueryEscape(query), limit)
	if err := c.Get(path, &results); err != nil {
		return nil, err
	}
	return results, nil
}

// ListSessions fetches all sessions across all missions.
func (c *Client) ListSessions() ([]*database.Session, error) {
	var responses []SessionResponse
	if err := c.Get("/sessions", &responses); err != nil {
		return nil, err
	}

	return toSessionSlice(responses), nil
}

// ListMissionSessions fetches all sessions for a mission.
func (c *Client) ListMissionSessions(missionID string) ([]*database.Session, error) {
	var responses []SessionResponse
	if err := c.Get("/sessions?mission_id="+missionID, &responses); err != nil {
		return nil, err
	}

	return toSessionSlice(responses), nil
}

// ResolveSessionID resolves a short ID or full UUID to the full session ID.
func (c *Client) ResolveSessionID(id string) (string, error) {
	var resp SessionResponse
	if err := c.Get("/sessions/"+id, &resp); err != nil {
		return "", err
	}
	return resp.ID, nil
}

// UpdateSession updates fields on a session via the server.
func (c *Client) UpdateSession(sessionID string, req UpdateSessionRequest) error {
	return c.Patch("/sessions/"+sessionID, req, nil)
}

// ============================================================================
// High-level repo API methods
// ============================================================================

// ListRepos fetches all repos from the server.
func (c *Client) ListRepos() ([]RepoResponse, error) {
	var repos []RepoResponse
	if err := c.Get("/repos", &repos); err != nil {
		return nil, err
	}
	return repos, nil
}

// AddRepo adds a repo via the server.
func (c *Client) AddRepo(req AddRepoRequest) (*AddRepoResponse, error) {
	var resp AddRepoResponse
	if err := c.Post("/repos", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// RemoveRepo removes a repo via the server.
func (c *Client) RemoveRepo(repoName string) error {
	return c.Delete("/repos/" + repoName)
}

// MoveRepo renames a repo in the library via the server.
func (c *Client) MoveRepo(oldName, newName string) error {
	req := MoveRepoRequest{NewName: newName}
	return c.Post("/repos/"+oldName+"/mv", req, nil)
}

// ============================================================================
// High-level server API methods
// ============================================================================

// GetServerLogs fetches server log content from the server.
// source is "server" or "requests"; if all is true, returns the entire file.
func (c *Client) GetServerLogs(source string, all bool) ([]byte, error) {
	path := "/server/logs?source=" + source
	if all {
		path += "&mode=all"
	}
	return c.GetRaw(path)
}

// ============================================================================
// High-level cron API methods
// ============================================================================

// ListCrons fetches the list of configured cron jobs from the server.
func (c *Client) ListCrons() ([]CronInfo, error) {
	var crons []CronInfo
	if err := c.Get("/crons", &crons); err != nil {
		return nil, err
	}
	return crons, nil
}

// CreateCron creates a new cron job via the server.
func (c *Client) CreateCron(req CreateCronRequest) (*CronInfo, error) {
	var result CronInfo
	if err := c.Post("/crons", req, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// UpdateCron updates an existing cron job via the server.
func (c *Client) UpdateCron(name string, req UpdateCronRequest) (*CronInfo, error) {
	var result CronInfo
	if err := c.Patch("/crons/"+name, req, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// DeleteCron removes a cron job via the server.
func (c *Client) DeleteCron(name string) error {
	return c.Delete("/crons/" + name)
}

// GetCronLogs fetches log content for a cron job by ID.
// If all is true, returns the entire log file; otherwise returns the last 200 lines.
func (c *Client) GetCronLogs(cronID string, all bool) ([]byte, error) {
	path := "/crons/" + cronID + "/logs"
	if all {
		path += "?mode=all"
	}
	return c.GetRaw(path)
}

// ============================================================================
// High-level stash API methods
// ============================================================================

// ListStashes fetches available stash files from the server.
func (c *Client) ListStashes() ([]StashListEntry, error) {
	var entries []StashListEntry
	if err := c.Get("/stash", &entries); err != nil {
		return nil, err
	}
	return entries, nil
}

// PushStash snapshots and stops all running missions.
// Returns (response, conflictResponse, error).
// If non-idle missions exist and force is false, response is nil and
// conflictResponse contains the non-idle missions.
func (c *Client) PushStash(force bool) (*StashPushResponse, *StashPushConflictResponse, error) {
	body := StashPushRequest{Force: force}

	pr, pw := io.Pipe()
	go func() {
		pw.CloseWithError(json.NewEncoder(pw).Encode(body))
	}()

	resp, err := c.httpClient.Post(c.baseURL+"/stash/push", "application/json", pr)
	if err != nil {
		return nil, nil, stacktrace.Propagate(err, "failed to connect to server")
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusConflict {
		var conflict StashPushConflictResponse
		if err := json.NewDecoder(resp.Body).Decode(&conflict); err != nil {
			return nil, nil, stacktrace.Propagate(err, "failed to decode conflict response")
		}
		return nil, &conflict, nil
	}

	if resp.StatusCode >= 400 {
		return nil, nil, c.decodeError(resp)
	}

	var pushResp StashPushResponse
	if err := json.NewDecoder(resp.Body).Decode(&pushResp); err != nil {
		return nil, nil, stacktrace.Propagate(err, "failed to decode push response")
	}
	return &pushResp, nil, nil
}

// PopStash restores missions from a stash. If stashID is empty, pops the
// most recent stash.
func (c *Client) PopStash(stashID string) (*StashPopResponse, error) {
	body := StashPopRequest{StashID: stashID}
	var resp StashPopResponse
	if err := c.Post("/stash/pop", body, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// HealthResponse represents the response from the /health endpoint.
type HealthResponse struct {
	Status  string            `json:"status"`
	Version string            `json:"version"`
	Loops   map[string]string `json:"loops"`
}

// GetHealth calls the /health endpoint and returns the server health status.
func (c *Client) GetHealth() (*HealthResponse, error) {
	var result HealthResponse
	if err := c.Get("/health", &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// ============================================================================
// High-level sleep API methods
// ============================================================================

// ListSleepWindows returns the current sleep mode windows.
func (c *Client) ListSleepWindows() ([]sleep.WindowDef, error) {
	var result []sleep.WindowDef
	if err := c.Get("/config/sleep/windows", &result); err != nil {
		return nil, err
	}
	return result, nil
}

// AddSleepWindow adds a new sleep window and returns the updated list.
func (c *Client) AddSleepWindow(window sleep.WindowDef) ([]sleep.WindowDef, error) {
	var result []sleep.WindowDef
	if err := c.Post("/config/sleep/windows", window, &result); err != nil {
		return nil, err
	}
	return result, nil
}

// RemoveSleepWindow removes a sleep window by index.
func (c *Client) RemoveSleepWindow(index int) error {
	return c.Delete(fmt.Sprintf("/config/sleep/windows/%d", index))
}

// ListNotifications retrieves notifications matching the given filter.
// All filter fields are optional; pass the zero value for an unfiltered list.
func (c *Client) ListNotifications(unreadOnly bool, sourceRepo, kind string) ([]NotificationResponse, error) {
	values := url.Values{}
	if unreadOnly {
		values.Set("unread", "true")
	}
	if sourceRepo != "" {
		values.Set("repo", sourceRepo)
	}
	if kind != "" {
		values.Set("kind", kind)
	}
	path := "/notifications"
	if encoded := values.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var result []NotificationResponse
	if err := c.Get(path, &result); err != nil {
		return nil, err
	}
	return result, nil
}

// GetNotification fetches a single notification by full UUID.
func (c *Client) GetNotification(id string) (*NotificationResponse, error) {
	var result NotificationResponse
	if err := c.Get("/notifications/"+id, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// CreateNotification posts a new notification and returns the created record.
func (c *Client) CreateNotification(req CreateNotificationRequest) (*NotificationResponse, error) {
	var result NotificationResponse
	if err := c.Post("/notifications", req, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// MarkNotificationRead sets read_at on the given notification. Idempotent.
func (c *Client) MarkNotificationRead(id string) error {
	return c.Post("/notifications/"+id+"/read", nil, nil)
}

// MarkNotificationUnread clears read_at on the given notification. Idempotent.
func (c *Client) MarkNotificationUnread(id string) error {
	return c.Post("/notifications/"+id+"/unread", nil, nil)
}

// CountUnreadNotifications returns the number of unread notifications.
func (c *Client) CountUnreadNotifications() (int, error) {
	var result struct {
		Count int `json:"count"`
	}
	if err := c.Get("/notifications/unread-count", &result); err != nil {
		return 0, err
	}
	return result.Count, nil
}

// ListWriteableCopies returns all configured writeable copies and their
// current sync status (ok / paused / missing).
func (c *Client) ListWriteableCopies() ([]WriteableCopyResponse, error) {
	var result []WriteableCopyResponse
	if err := c.Get("/writeable-copies", &result); err != nil {
		return nil, err
	}
	return result, nil
}

func (c *Client) decodeError(resp *http.Response) error {
	var errResp errorResponse
	if err := json.NewDecoder(resp.Body).Decode(&errResp); err != nil {
		return &ResponseError{StatusCode: resp.StatusCode, Err: stacktrace.NewError("server returned status %d", resp.StatusCode)}
	}
	return &ResponseError{StatusCode: resp.StatusCode, Err: fmt.Errorf("%s", errResp.Message)}
}

// ResponseError is the error a Client returns when the server answers with an
// HTTP error status. Its message is the server's, so callers that only print
// errors see no change; callers that must branch on the status use IsNotFound.
type ResponseError struct {
	StatusCode int
	Err        error
}

func (e *ResponseError) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("server returned status %d", e.StatusCode)
	}
	return e.Err.Error()
}

func (e *ResponseError) Unwrap() error { return e.Err }

// IsNotFound reports whether err is a 404 from the server: the route does not
// exist on that server version, or the resource it names does not.
func IsNotFound(err error) bool {
	var responseErr *ResponseError
	return errors.As(err, &responseErr) && responseErr.StatusCode == http.StatusNotFound
}

// DoctorClaude is where the server finds claude and what it reports.
type DoctorClaude struct {
	Path    string `json:"path"`
	Source  string `json:"source"`
	Version string `json:"version"`
	Error   string `json:"error"`
}

// DoctorCheck is one pass/fail line of GET /doctor.
type DoctorCheck struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// DoctorResponse is the response from GET /doctor.
type DoctorResponse struct {
	ServerVersion string        `json:"server_version"`
	ShellPathMode string        `json:"shell_path_mode"`
	PathSource    string        `json:"path_source"`
	Path          string        `json:"path"`
	Claude        DoctorClaude  `json:"claude"`
	Checks        []DoctorCheck `json:"checks"`
}

// GetDoctor calls GET /doctor.
func (c *Client) GetDoctor() (*DoctorResponse, error) {
	var result DoctorResponse
	if err := c.Get("/doctor", &result); err != nil {
		return nil, err
	}
	return &result, nil
}
