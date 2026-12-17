package shellpath

import (
	"path/filepath"
	"testing"
)

func TestUserShell(t *testing.T) {
	got, err := UserShell(func(string) string { return "/bin/fish" })
	if err != nil || got != "/bin/fish" {
		t.Errorf("got %q, %v", got, err)
	}
	got, err = UserShell(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(got) {
		t.Errorf("got %q, want absolute path", got)
	}
}
