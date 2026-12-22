package mission

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runGitForTest(t *testing.T, dirpath string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dirpath
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %s: %v", args, output, err)
	}
}

// After the hang the same repo has to refresh again: git killed outright leaves
// an index.lock that would fail every later reset.
func TestForceUpdateRepo_RecoversFromAGitCommandThatNeverReturns(t *testing.T) {
	const hang = "sleep 120 & wait"
	for name, setting := range map[string]string{
		"fetch": "remote.origin.uploadpack",
		"reset": "filter.slow.smudge",
	} {
		t.Run(name, func(t *testing.T) {
			sourceURL := makeSourceRepo(t)
			sourceDirpath := strings.TrimPrefix(sourceURL, "file://")
			repoDirpath := filepath.Join(t.TempDir(), "library")
			runGitForTest(t, "", "clone", "-q", sourceURL, repoDirpath)
			for _, file := range []string{".gitattributes", "new.slow"} {
				if err := os.WriteFile(filepath.Join(sourceDirpath, file), []byte("*.slow filter=slow\n"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			runGitForTest(t, sourceDirpath, "add", "-A")
			runGitForTest(t, sourceDirpath, "-c", "commit.gpgsign=false", "commit", "-q", "-m", "second")
			runGitForTest(t, repoDirpath, "config", setting, hang)
			originalTimeout := gitOperationTimeout
			t.Cleanup(func() { gitOperationTimeout = originalTimeout })

			gitOperationTimeout = 3 * time.Second
			startedAt := time.Now()
			err := ForceUpdateRepo(repoDirpath)
			if err == nil || !strings.Contains(err.Error(), "timed out after 3s") || !strings.Contains(err.Error(), "git "+name) {
				t.Fatalf("expected git %s to time out, got %v", name, err)
			}
			if took := time.Since(startedAt); took > 30*time.Second {
				t.Errorf("expected to return soon after the timeout, took %v", took)
			}

			gitOperationTimeout = originalTimeout
			runGitForTest(t, repoDirpath, "config", "--unset", setting)
			if err := ForceUpdateRepo(repoDirpath); err != nil {
				t.Fatalf("expected the repo to refresh once nothing hangs, got %v", err)
			}
			if _, err := os.Stat(filepath.Join(repoDirpath, "new.slow")); err != nil {
				t.Errorf("expected the new commit to be checked out: %v", err)
			}
		})
	}
}
