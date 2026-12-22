//go:build rexlive

package rex

import (
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

type testLogger struct{ t *testing.T }

func (l testLogger) Printf(f string, a ...any) { l.t.Logf(f, a...) }

// envProbe writes what a block's environment provides to file, never a secret
// value: where claude resolves, whether CLAUDE_CODE_OAUTH_TOKEN is set, and
// the start time. Then it execs program, so the block's child becomes program.
func envProbe(file, program string) string {
	return `{ echo "claude=$(command -v claude)"; ` +
		`if [ -n "$CLAUDE_CODE_OAUTH_TOKEN" ]; then echo tok=set; else echo tok=unset; fi; ` +
		`echo "start=$(perl -MTime::HiRes=time -e 'printf "%.3f", time')"; } > ` + file + `; exec ` + program
}

func readProbe(t *testing.T, file string) map[string]string {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("probe file %s: %v", file, err)
	}
	m := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		k, v, _ := strings.Cut(line, "=")
		m[k] = v
	}
	return m
}

// TestLiveRespawn exercises RespawnPane against a running Rex server in a
// throwaway session, then deletes that session. Run with:
//
//	go test -count=1 -tags rexlive -run TestLiveRespawn -v ./internal/rex/
func TestLiveRespawn(t *testing.T) {
	session := fmt.Sprintf("agenc-task4b-%06d", rand.Intn(1000000))
	dir := t.TempDir()
	oldFile, newFile := filepath.Join(dir, "old.txt"), filepath.Join(dir, "new.txt")
	b := NewBackend(session, filepath.Join(t.TempDir(), "pool-id"), testLogger{t})
	defer func() {
		out, err := exec.Command("rex", "--autostart=false", "kill", session).CombinedOutput()
		t.Logf("cleanup: rex kill %s: err=%v out=%s", session, err, strings.TrimSpace(string(out)))
	}()

	oldID, err := b.CreatePoolWindow("respawn-probe", envProbe(oldFile, "sleep 300"))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(700 * time.Millisecond)
	before, err := b.inspectBlock(oldID)
	if err != nil {
		t.Fatal(err)
	}
	oldPID := livePID(t, b, oldID)
	oldEnv := readProbe(t, oldFile)
	t.Logf("session=%s old block=%s window=%s old child pid=%d (%s)", session, oldID, before.Block.WindowID, oldPID, psCmd(oldPID))
	t.Logf("window-new block env: claude=%q tok=%s", oldEnv["claude"], oldEnv["tok"])

	var deathTime float64
	newID, err := b.RespawnPane(oldID, envProbe(newFile, "sleep 301"), func() error {
		if err := syscall.Kill(oldPID, syscall.SIGTERM); err != nil {
			return err
		}
		for syscall.Kill(oldPID, 0) == nil {
			time.Sleep(5 * time.Millisecond)
		}
		deathTime = float64(time.Now().UnixNano()) / 1e9
		t.Logf("beforeRespawn: old pid %d dead at %.3f", oldPID, deathTime)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("RespawnPane returned %s", newID)
	time.Sleep(1500 * time.Millisecond)

	newEnv := readProbe(t, newFile)
	t.Logf("respawned block env: claude=%q tok=%s start=%s", newEnv["claude"], newEnv["tok"], newEnv["start"])
	if newEnv["claude"] == "" {
		t.Errorf("respawned block cannot resolve claude (window-new block resolves %q): login environment missing", oldEnv["claude"])
	}
	if newEnv["claude"] != oldEnv["claude"] || newEnv["tok"] != oldEnv["tok"] {
		t.Errorf("respawned env (claude=%q tok=%s) differs from window-new env (claude=%q tok=%s)",
			newEnv["claude"], newEnv["tok"], oldEnv["claude"], oldEnv["tok"])
	}
	start, _ := strconv.ParseFloat(newEnv["start"], 64)
	t.Logf("old death %.3f, new start %.3f (start-death=%.3fs)", deathTime, start, start-deathTime)
	if !(start > deathTime) {
		t.Errorf("new command started at %.3f, not after the old process died at %.3f", start, deathTime)
	}

	if newID == oldID {
		t.Errorf("new block ID equals old: %s", newID)
	}
	if !b.PaneExists(newID) {
		t.Errorf("new block %s does not exist", newID)
	}
	if b.PaneExists(oldID) {
		t.Errorf("old block %s still exists", oldID)
	}
	after, err := b.inspectBlock(newID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Block.WindowID != before.Block.WindowID {
		t.Errorf("window changed: %s -> %s", before.Block.WindowID, after.Block.WindowID)
	}
	ids, err := b.windowBlocks(after)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("window %s blocks after respawn: %v", after.Block.WindowID, ids)

	newPID := livePID(t, b, newID)
	cmd := psCmd(newPID)
	t.Logf("new child pid=%d command=%q user-owned=%v", newPID, cmd, pidUID(newPID) == os.Getuid())
	if cmd != "sleep 301" {
		t.Errorf("new child runs %q, want sleep 301", cmd)
	}
	pg, _ := exec.Command("pgrep", "-fx", "sleep 301").Output()
	var sleepPIDs []int
	for _, f := range strings.Fields(string(pg)) {
		p, _ := strconv.Atoi(f)
		sleepPIDs = append(sleepPIDs, p)
	}
	t.Logf("pgrep -fx 'sleep 301': %v", sleepPIDs)
	if len(sleepPIDs) != 1 || sleepPIDs[0] != newPID {
		t.Errorf("block child pid %d != sleep 301 pid(s) %v", newPID, sleepPIDs)
	}
}

func livePID(t *testing.T, b *Backend, block string) int {
	t.Helper()
	out, err := b.rex("block", "call", "-b", block, "process")
	if err != nil {
		t.Fatal(err)
	}
	pid, err := parseProcessPID(out)
	if err != nil || pid == 0 {
		t.Fatalf("no child pid for %s: %v %s", block, err, out)
	}
	return pid
}

func psCmd(pid int) string {
	out, _ := exec.Command("ps", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
	return strings.TrimSpace(string(out))
}

func pidUID(pid int) int {
	out, _ := exec.Command("ps", "-o", "uid=", "-p", strconv.Itoa(pid)).Output()
	uid, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return uid
}
