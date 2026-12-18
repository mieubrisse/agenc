package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/odyssey/agenc/internal/config"
)

// A temporary clone directory (".<leaf>.clone-<random>") sits beside real
// repos while a clone runs. It must not reach the pickers, Rex New Mission or
// the substring auto-select as if it were a repo.
func TestListRepoLibrary_SkipsInProgressClones(t *testing.T) {
	agencDirpath := t.TempDir()
	for _, rel := range []string{"github.com/owner/real", "github.com/owner/.x.clone-1"} {
		if err := os.MkdirAll(filepath.Join(config.GetReposDirpath(agencDirpath), rel), 0755); err != nil {
			t.Fatal(err)
		}
	}
	entries := listRepoLibrary(agencDirpath)
	if len(entries) != 1 || entries[0].RepoName != "github.com/owner/real" {
		t.Errorf("entries = %+v, want only github.com/owner/real", entries)
	}
}
