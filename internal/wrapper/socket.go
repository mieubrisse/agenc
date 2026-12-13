package wrapper

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"
)

// StatusResponse is the JSON response for GET /status.
type StatusResponse struct {
	ClaudeState     string `json:"claude_state"`
	HasConversation bool   `json:"has_conversation"`
}

// ClaudeUpdateRequest is the JSON body for POST /claude-update.
//
// NotificationType, AgentID and HookError are only populated for the events
// whose stdin payload the CLI reads (Notification, StopFailure). PayloadParsed
// distinguishes "the payload said this field was empty" from "the payload
// could not be read at all" — see claudeHookPayload in the cmd package.
type ClaudeUpdateRequest struct {
	Event            string `json:"event"`
	NotificationType string `json:"notification_type"`
	// AgentID is Claude Code's `agent_id`: set only when the hook fired from
	// inside a subagent, absent for the main thread — including in `--agent`
	// sessions, which is the part that makes it safe to key on here.
	AgentID string `json:"agent_id"`
	// HookError is Claude Code's `error` on StopFailure — the kind of API
	// failure that killed the turn (rate_limit, overloaded, server_error, …).
	// Logged for later diagnosis, and branched on for exactly one value:
	// rate_limit means the turn may still resume when the quota resets, so it
	// is not treated as the turn ending.
	HookError     string `json:"hook_error"`
	PayloadParsed bool   `json:"payload_parsed"`
}

// CommandResponse is the JSON response for POST /claude-update.
type CommandResponse struct {
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

// Command is an internal representation of a command sent through the event
// loop channel. Not serialized to JSON — the HTTP handlers construct it from
// typed request structs.
type Command struct {
	Command          string
	Event            string
	NotificationType string
	AgentID          string
	HookError        string
	PayloadParsed    bool
}

// commandWithResponse pairs a Command with a channel for sending back the CommandResponse.
type commandWithResponse struct {
	cmd        Command
	responseCh chan<- CommandResponse
}

const (
	httpReadTimeout  = 5 * time.Second
	httpWriteTimeout = 5 * time.Second
)

// startHTTPServer creates an HTTP server listening on a unix socket at
// socketFilepath. It serves endpoints: GET /status and POST /claude-update.
// The server shuts down when ctx is cancelled.
func startHTTPServer(ctx context.Context, socketFilepath string, w *Wrapper, logger *slog.Logger) {
	// Remove stale socket file from a previous run
	if err := os.Remove(socketFilepath); err != nil && !os.IsNotExist(err) {
		logger.Warn("Failed to remove stale socket file", "path", socketFilepath, "error", err)
		return
	}

	listener, err := net.Listen("unix", socketFilepath)
	if err != nil {
		logger.Warn("Failed to create wrapper socket", "path", socketFilepath, "error", err)
		return
	}

	// Set restrictive permissions (mode 0600) on the socket to prevent
	// unauthorized access. The socket provides control over the wrapper
	// process (restart commands, state updates), so it should only be
	// accessible to the owner.
	if err := os.Chmod(socketFilepath, 0600); err != nil {
		logger.Warn("Failed to set socket permissions", "path", socketFilepath, "error", err)
		listener.Close()
		_ = os.Remove(socketFilepath)
		return
	}

	// The listener is accepting from here on: connections queue until Serve
	// picks them up below.
	w.markSocketReady()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", handleStatus(w))
	mux.HandleFunc("POST /claude-update", handleClaudeUpdateHTTP(w, logger))

	server := &http.Server{
		Handler:      mux,
		ReadTimeout:  httpReadTimeout,
		WriteTimeout: httpWriteTimeout,
	}

	// Shut down the server when the context is cancelled
	go func() {
		<-ctx.Done()
		server.Close()
		_ = os.Remove(socketFilepath)
	}()

	if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
		logger.Warn("HTTP server exited with error", "error", err)
	}
}

// handleStatus returns the current Claude state. This handler reads state
// directly with stateMu — it does NOT go through the command channel because
// it is a read-only operation.
func handleStatus(w *Wrapper) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		w.stateMu.RLock()
		resp := StatusResponse{
			ClaudeState:     w.getClaudeStateString(),
			HasConversation: w.hasConversation,
		}
		w.stateMu.RUnlock()

		rw.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(rw).Encode(resp) // response already started; encode error cannot be propagated
	}
}

// handleClaudeUpdateHTTP sends a claude_update command through the event loop
// channel and waits for the response.
func handleClaudeUpdateHTTP(w *Wrapper, logger *slog.Logger) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		var req ClaudeUpdateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeCommandResponse(rw, http.StatusBadRequest, CommandResponse{
				Status: "error",
				Error:  "invalid JSON",
			})
			return
		}

		logger.Info("Received claude_update request", "event", req.Event, "notification_type", req.NotificationType)

		cmd := Command{
			Command:          "claude_update",
			Event:            req.Event,
			NotificationType: req.NotificationType,
			AgentID:          req.AgentID,
			HookError:        req.HookError,
			PayloadParsed:    req.PayloadParsed,
		}

		resp := sendCommandAndWait(w.commandCh, cmd)
		writeCommandResponse(rw, http.StatusOK, resp)
	}
}

// sendCommandAndWait sends a command through the event loop channel and blocks
// until the main loop processes it and returns a response.
func sendCommandAndWait(commandCh chan<- commandWithResponse, cmd Command) CommandResponse {
	responseCh := make(chan CommandResponse, 1)
	commandCh <- commandWithResponse{cmd: cmd, responseCh: responseCh}
	return <-responseCh
}

// writeCommandResponse writes a CommandResponse as JSON to the HTTP response writer.
func writeCommandResponse(rw http.ResponseWriter, statusCode int, resp CommandResponse) {
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(statusCode)
	_ = json.NewEncoder(rw).Encode(resp) // response already started; encode error cannot be propagated
}
