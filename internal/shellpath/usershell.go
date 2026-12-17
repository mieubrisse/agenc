package shellpath

import (
	"context"
	"fmt"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const userDBTimeout = 5 * time.Second

// UserShell returns $SHELL if it is an absolute path; otherwise the login
// shell recorded in the user database for the current user.
func UserShell(getenv func(string) string) (string, error) {
	if s := getenv("SHELL"); filepath.IsAbs(s) {
		return s, nil
	}
	u, err := user.Current()
	if err != nil {
		return "", fmt.Errorf("current user: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), userDBTimeout)
	defer cancel()

	var shell string
	if runtime.GOOS == "darwin" {
		out, err := exec.CommandContext(ctx, "/usr/bin/dscl", ".", "-read", "/Users/"+u.Username, "UserShell").Output()
		if err != nil {
			return "", fmt.Errorf("dscl: %w", err)
		}
		for _, line := range strings.Split(string(out), "\n") {
			if rest, ok := strings.CutPrefix(line, "UserShell:"); ok {
				shell = strings.TrimSpace(rest)
				break
			}
		}
	} else {
		out, err := exec.CommandContext(ctx, "getent", "passwd", u.Username).Output()
		if err != nil {
			return "", fmt.Errorf("getent: %w", err)
		}
		fields := strings.Split(strings.TrimSpace(string(out)), ":")
		if len(fields) >= 7 {
			shell = fields[6]
		}
	}
	if !filepath.IsAbs(shell) {
		return "", fmt.Errorf("no absolute login shell found for user %q", u.Username)
	}
	return shell, nil
}
