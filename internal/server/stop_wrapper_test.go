package server

import (
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/odyssey/agenc/internal/config"
)

// TestStopWrapperKeepsReplacementPIDFile pins the PID-file race: under Rex the
// replacement wrapper can write its own PID before stopWrapper sees the old
// process die. stopWrapper must then leave the file alone, or the new wrapper
// looks stopped and the next attach starts a second one.
func TestStopWrapperKeepsReplacementPIDFile(t *testing.T) {
	tmpDir := t.TempDir()
	srv := &Server{agencDirpath: tmpDir, logger: log.New(os.Stderr, "", 0)}
	missionID := "11111111-2222-3333-4444-555555555555"
	if err := os.MkdirAll(config.GetMissionDirpath(tmpDir, missionID), 0o755); err != nil {
		t.Fatal(err)
	}
	pidFilepath := config.GetMissionPIDFilepath(tmpDir, missionID)
	readyFilepath := filepath.Join(tmpDir, "ready")
	const replacementPID = "4242"

	// The old wrapper: on SIGTERM it writes the replacement's PID into the
	// file, then exits, which is the order the race produces.
	script := `trap 'printf ` + replacementPID + ` > "$1"; exit 0' TERM; : > "$2"; while :; do sleep 0.05; done`
	child := exec.Command("sh", "-c", script, "sh", pidFilepath, readyFilepath)
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	// Reap concurrently so the exited child is not a zombie that answers signal 0.
	go func() { _ = child.Wait() }()
	t.Cleanup(func() { _ = child.Process.Kill() })

	if err := os.WriteFile(pidFilepath, []byte(strconv.Itoa(child.Process.Pid)), 0o644); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(readyFilepath); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("old wrapper never installed its TERM trap")
		}
		time.Sleep(10 * time.Millisecond)
	}

	if err := srv.stopWrapper(missionID); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(pidFilepath)
	if err != nil {
		t.Fatalf("stopWrapper removed the replacement wrapper's PID file: %v", err)
	}
	if string(data) != replacementPID {
		t.Fatalf("PID file = %q, want %q", data, replacementPID)
	}
}

// TestStopWrapperRemovesOwnPIDFile is the other half: when the file still
// holds the PID stopWrapper read, it is removed as before.
func TestStopWrapperRemovesOwnPIDFile(t *testing.T) {
	tmpDir := t.TempDir()
	srv := &Server{agencDirpath: tmpDir, logger: log.New(os.Stderr, "", 0)}
	missionID := "11111111-2222-3333-4444-666666666666"
	if err := os.MkdirAll(config.GetMissionDirpath(tmpDir, missionID), 0o755); err != nil {
		t.Fatal(err)
	}
	pidFilepath := config.GetMissionPIDFilepath(tmpDir, missionID)

	child := exec.Command("sleep", "300")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = child.Wait() }()
	t.Cleanup(func() { _ = child.Process.Kill() })
	if err := os.WriteFile(pidFilepath, []byte(strconv.Itoa(child.Process.Pid)), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := srv.stopWrapper(missionID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pidFilepath); !os.IsNotExist(err) {
		t.Fatalf("PID file still present after stopping its own wrapper: %v", err)
	}
}
