package server

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// TestClientAttachMissionResponseDecodesLocation: the client sends the
// caller's pane to the attach route and hands back the location fields the
// server reports, so agenc rex attach-mission can print where the tab is.
func TestClientAttachMissionResponseDecodesLocation(t *testing.T) {
	// A short /tmp root keeps the socket path under the unix socket cap.
	dirpath, err := os.MkdirTemp("/tmp", "agenc-client-")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dirpath) })
	socketFilepath := filepath.Join(dirpath, "s.sock")
	listener, err := net.Listen("unix", socketFilepath)
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	var gotPath string
	var gotReq AttachRequest
	httpServer := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &gotReq)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"attached","terminal_session_id":"session:s1","terminal_window_id":"window:w1"}`)
	})}
	go func() { _ = httpServer.Serve(listener) }()
	t.Cleanup(func() { _ = httpServer.Close() })

	resp, err := NewClient(socketFilepath).AttachMissionResponse("m1", "", "block:b1", false)
	if err != nil {
		t.Fatalf("AttachMissionResponse: %v", err)
	}
	if gotPath != "/missions/m1/attach" || gotReq.CallingPane != "block:b1" || gotReq.TmuxSession != "" {
		t.Errorf("request = %s %+v, want /missions/m1/attach with calling_pane block:b1", gotPath, gotReq)
	}
	if resp.Status != "attached" || resp.TerminalSessionID != "session:s1" || resp.TerminalWindowID != "window:w1" {
		t.Errorf("response = %+v, want attached at session:s1 / window:w1", resp)
	}
}
