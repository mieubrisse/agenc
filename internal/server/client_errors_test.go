package server

import (
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// startStatusStubServer serves every request with the given status and no JSON
// body, the way a server without a route answers, and returns a client for it.
func startStatusStubServer(t *testing.T, status int) *Client {
	t.Helper()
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
	httpServer := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "nope", status)
	})}
	go func() { _ = httpServer.Serve(listener) }()
	t.Cleanup(func() { _ = httpServer.Close() })
	return NewClient(socketFilepath)
}

// A wrapper talking to a server that has no status-changed route (or no such
// mission) gets a 404. The wrapper must be able to tell that apart from a
// failure worth retrying.
func TestClientErrorCarriesNotFound(t *testing.T) {
	err := startStatusStubServer(t, http.StatusNotFound).NotifyStatusChanged("m")
	if err == nil {
		t.Fatal("NotifyStatusChanged returned nil for a 404")
	}
	if !IsNotFound(err) {
		t.Errorf("IsNotFound(%v) = false, want true", err)
	}
}

func TestClientErrorOtherStatusIsNotNotFound(t *testing.T) {
	err := startStatusStubServer(t, http.StatusInternalServerError).NotifyStatusChanged("m")
	if err == nil {
		t.Fatal("NotifyStatusChanged returned nil for a 500")
	}
	if IsNotFound(err) {
		t.Errorf("IsNotFound(%v) = true for a 500, want false", err)
	}
}
