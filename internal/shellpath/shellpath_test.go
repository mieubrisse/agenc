package shellpath

import (
	"context"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{"noise around markers", "rc-noise\n__AGENC_PATH_BEGIN__\n/a:/b\n__AGENC_PATH_END__\ntrailing\n", "/a:/b", false},
		{"spaces kept", "__AGENC_PATH_BEGIN__\n/a:/Library/Application Support/x/bin:/b\n__AGENC_PATH_END__\n", "/a:/Library/Application Support/x/bin:/b", false},
		{"iterm2 escapes before begin marker", "\x1b]1337;RemoteHost=user@host\x07\x1b]1337;CurrentDir=/some/dir\x07\x1b]1337;ShellIntegrationVersion=14;shell=zsh\x07__AGENC_PATH_BEGIN__\n/a/bin:/usr/bin\n__AGENC_PATH_END__\n", "/a/bin:/usr/bin", false},
		{"markers at line end with CRLF", "noise\x07__AGENC_PATH_BEGIN__\r\n/a:/b\r\nnoise__AGENC_PATH_END__\r\n", "/a:/b", false},
		{"marker mid-line is not a marker", "echo __AGENC_PATH_BEGIN__ done\n/x\n__AGENC_PATH_END__\n", "", true},
		{"no begin", "/a:/b\n__AGENC_PATH_END__\n", "", true},
		{"begin without end", "__AGENC_PATH_BEGIN__\n/a:/b\n", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Parse([]byte(tt.in))
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSanitize(t *testing.T) {
	if got := Sanitize("/a::/b:.:rel/bin:/c"); got != "/a:/b:/c" {
		t.Errorf("got %q", got)
	}
}

func TestMerge(t *testing.T) {
	got := Merge("/s1:/s2", "/opt/homebrew/bin:/s1:/i1:/i1")
	if want := "/s1:/s2:/opt/homebrew/bin:/i1"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestMerge_DropsRelativeAndEmpty(t *testing.T) {
	got := Merge("/s1", ":/i1:.:rel/bin::/s1")
	if want := "/s1:/i1"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestParseMode(t *testing.T) {
	for _, s := range []string{"interactive", "login", "off"} {
		m, err := ParseMode(s)
		if err != nil || string(m) != s {
			t.Errorf("ParseMode(%q) = %q, %v", s, m, err)
		}
	}
	for _, s := range []string{"", "Interactive"} {
		if _, err := ParseMode(s); err == nil {
			t.Errorf("ParseMode(%q) should error", s)
		}
	}
}

// writeStandInShell writes a #!/bin/sh script that ignores its flags and runs
// its last argument with /bin/sh -c, prefixed by prelude.
func writeStandInShell(t *testing.T, dir, prelude string) string {
	t.Helper()
	p := filepath.Join(dir, "fakeshell")
	body := "#!/bin/sh\n" + prelude + "\nfor last; do :; done\nexec /bin/sh -c \"$last\"\n"
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func findOnPath(path, name string) string {
	for _, d := range strings.Split(path, ":") {
		c := filepath.Join(d, name)
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return c
		}
	}
	return ""
}

func zshFixture(t *testing.T) (home string, env []string, cronPath string) {
	t.Helper()
	if _, err := os.Stat("/bin/zsh"); err != nil {
		t.Skip("/bin/zsh not present")
	}
	home = t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	rc := "echo rc-noise\nexport PATH=\"$HOME/.local/bin:$PATH\"\n"
	if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte(rc), 0o644); err != nil {
		t.Fatal(err)
	}
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	cronPath = "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"
	env = []string{"HOME=" + home, "USER=" + u.Username, "PATH=" + cronPath}
	return
}

func TestResolve_RealZshInteractiveSeesZshrc(t *testing.T) {
	home, env, cronPath := zshFixture(t)
	want := filepath.Join(home, ".local", "bin", "claude")
	// Before: the fixed PATH does not reach the stub (a real claude elsewhere
	// on this machine may still be found, but never the user's own).
	if found := findOnPath(cronPath, "claude"); found == want {
		t.Fatalf("fixed PATH already finds the stub at %q", found)
	}
	got, err := Resolve(context.Background(), Options{Shell: "/bin/zsh", Mode: ModeInteractive, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	if found := findOnPath(got, "claude"); found != want {
		t.Errorf("first claude = %q, want %q (PATH %q)", found, want, got)
	}
}

func TestResolve_RealZshLoginMissesZshrc(t *testing.T) {
	home, env, _ := zshFixture(t)
	got, err := Resolve(context.Background(), Options{Shell: "/bin/zsh", Mode: ModeLogin, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, filepath.Join(home, ".local", "bin")) {
		t.Errorf("login mode PATH unexpectedly contains .local/bin: %q", got)
	}
}

func pidDead(pid int) bool {
	return syscall.Kill(pid, 0) == syscall.ESRCH
}

func readPid(t *testing.T, file string) int {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

func waitDead(pid int) bool {
	for i := 0; i < 50; i++ {
		if pidDead(pid) {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

func TestResolve_TimeoutKillsProcessGroup(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	sh := writeStandInShell(t, dir, "sleep 60 &\necho $! > "+pidFile+"\nsleep 60")
	start := time.Now()
	_, err := Resolve(context.Background(), Options{Shell: sh, Mode: ModeLogin, Timeout: 500 * time.Millisecond, Env: []string{"PATH=/bin:/usr/bin"}})
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if el := time.Since(start); el > 3*time.Second {
		t.Errorf("took %v", el)
	}
	if pid := readPid(t, pidFile); !waitDead(pid) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Errorf("background child %d survived the timeout", pid)
	}
}

func TestResolve_BackgroundChildHoldingPipe(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	sh := writeStandInShell(t, dir, "sleep 30 &\necho $! > "+pidFile)
	got, err := Resolve(context.Background(), Options{Shell: sh, Mode: ModeLogin, Env: []string{"PATH=/bin:/usr/bin"}})
	if err != nil {
		t.Fatal(err)
	}
	if got != "/bin:/usr/bin" {
		t.Errorf("got %q", got)
	}
	if pid := readPid(t, pidFile); !waitDead(pid) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Errorf("background child %d survived", pid)
	}
}

// A startup file running `set -x` can print an exported token to stderr, and
// errors reach the server log, so no error may carry the shell's stderr.
func TestResolve_NonZeroExitKeepsStderrOutOfError(t *testing.T) {
	sh := filepath.Join(t.TempDir(), "failshell")
	if err := os.WriteFile(sh, []byte("#!/bin/sh\necho SECRET_TOKEN=s3cr3t >&2\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := Resolve(context.Background(), Options{Shell: sh, Mode: ModeLogin, Env: []string{"PATH=/bin"}})
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), "s3cr3t") || strings.Contains(err.Error(), "SECRET_TOKEN") {
		t.Errorf("error carries the shell's stderr: %v", err)
	}
	if !strings.Contains(err.Error(), "exit status 3") {
		t.Errorf("error should name the exit status: %v", err)
	}
}

func TestResolve_NoMarkersKeepsStderrOutOfError(t *testing.T) {
	sh := filepath.Join(t.TempDir(), "nomarkers")
	if err := os.WriteFile(sh, []byte("#!/bin/sh\necho SECRET_TOKEN=s3cr3t >&2\necho nothing\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := Resolve(context.Background(), Options{Shell: sh, Mode: ModeLogin, Env: []string{"PATH=/bin"}})
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), "s3cr3t") || strings.Contains(err.Error(), "nothing") {
		t.Errorf("error carries shell output: %v", err)
	}
}

func TestResolve_RunsInDir(t *testing.T) {
	dir := t.TempDir()
	want, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	// The stand-in prints its working directory as the "PATH".
	sh := filepath.Join(t.TempDir(), "pwdshell")
	body := "#!/bin/sh\n/bin/echo __AGENC_PATH_BEGIN__\n/bin/pwd -P\n/bin/echo __AGENC_PATH_END__\n"
	if err := os.WriteFile(sh, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := Resolve(context.Background(), Options{Shell: sh, Mode: ModeLogin, Dir: dir, Env: []string{"PATH=/bin"}})
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("shell ran in %q, want %q", got, want)
	}
}

func TestResolve_RelativeShell(t *testing.T) {
	if _, err := Resolve(context.Background(), Options{Shell: "zsh", Mode: ModeLogin}); err == nil {
		t.Fatal("expected error")
	}
}

func TestResolve_OffAndNonExecutable(t *testing.T) {
	if _, err := Resolve(context.Background(), Options{Shell: "/bin/sh", Mode: ModeOff}); err == nil {
		t.Error("ModeOff should error")
	}
	p := filepath.Join(t.TempDir(), "noexec")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(context.Background(), Options{Shell: p, Mode: ModeLogin}); err == nil {
		t.Error("non-executable shell should error")
	}
}

func TestResolve_StandInReturnsSanitisedPath(t *testing.T) {
	sh := writeStandInShell(t, t.TempDir(), "PATH=\"/x/bin::rel:/y/bin\"; export PATH")
	got, err := Resolve(context.Background(), Options{Shell: sh, Mode: ModeInteractive, Env: []string{"PATH=/bin:/usr/bin"}})
	if err != nil {
		t.Fatal(err)
	}
	if got != "/x/bin:/y/bin" {
		t.Errorf("got %q", got)
	}
}
