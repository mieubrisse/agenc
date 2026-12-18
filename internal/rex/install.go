package rex

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/mieubrisse/stacktrace"

	"github.com/odyssey/agenc/internal/config"
)

// The marker block inject adds to init.lua. Uninstall recognises the block
// only in exactly this form (LF or CRLF), so a block someone edited is
// refused rather than half-removed.
const (
	sentinelBegin    = "-- >>> AgenC keybindings (agenc rex uninject removes this) >>>"
	sentinelEnd      = "-- <<< AgenC keybindings <<<"
	includeLine      = `require("agenc")`
	agencLuaFilename = "agenc.lua"
	// agencLuaHeader is GenerateAgencLua's first line. A file that does not
	// start with it was not written by AgenC and is never overwritten or
	// deleted.
	agencLuaHeader = "-- AgenC keybindings for Rex\n"
	// rexServerPATH is the Rex server's own PATH, the floor when the caller
	// has none.
	rexServerPATH = "/usr/bin:/bin:/usr/sbin:/sbin"
)

func markerBlock(nl string) string {
	return sentinelBegin + nl + includeLine + nl + sentinelEnd
}

// RexConfigFilepath is the init.lua Rex reads, by Rex's own precedence:
// REX_CONFIG, then $XDG_CONFIG_HOME/rex/init.lua, then ~/.config/rex/init.lua.
func RexConfigFilepath(getenv func(string) string, home string) string {
	if p := getenv("REX_CONFIG"); p != "" {
		return filepath.Clean(p)
	}
	if x := getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "rex", "init.lua")
	}
	return filepath.Join(home, ".config", "rex", "init.lua")
}

// CurrentRexConfigFilepath is RexConfigFilepath for this process, made
// absolute. A relative REX_CONFIG is refused.
func CurrentRexConfigFilepath() (string, error) {
	if rc := os.Getenv("REX_CONFIG"); rc != "" && !filepath.IsAbs(rc) {
		return "", stacktrace.NewError("REX_CONFIG is %q, a relative path, which AgenC and the Rex server could resolve against different directories; set REX_CONFIG to an absolute path", rc)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", stacktrace.Propagate(err, "failed to determine the home directory")
	}
	p, err := filepath.Abs(RexConfigFilepath(os.Getenv, home))
	if err != nil {
		return "", stacktrace.Propagate(err, "failed to resolve the Rex config path")
	}
	return p, nil
}

// GuardTestEnv refuses, under AGENC_TEST_ENV, any init.lua outside
// agencDirpath, so a test can never touch the user's real Rex config. The
// nearest existing ancestor of the path is resolved through symlinks first,
// so a link inside the dirpath that points outside is refused too.
func GuardTestEnv(initPath, agencDirpath string) error {
	if !config.IsTestEnv() {
		return nil
	}
	abs, err := filepath.Abs(initPath)
	if err != nil {
		return stacktrace.Propagate(err, "failed to resolve '%s'", initPath)
	}
	dir, err := resolveExistingPrefix(filepath.Dir(abs))
	if err != nil {
		return err
	}
	root, err := filepath.EvalSymlinks(agencDirpath)
	if err != nil {
		root = filepath.Clean(agencDirpath)
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return stacktrace.NewError("refusing to touch the Rex config at '%s': %s is set and the path is outside %s; point REX_CONFIG inside the test environment", initPath, config.TestEnvVar, agencDirpath)
	}
	return nil
}

// resolveExistingPrefix resolves symlinks in the longest existing prefix of
// the clean absolute path p and appends the rest unchanged.
func resolveExistingPrefix(p string) (string, error) {
	var rest []string
	for {
		resolved, err := filepath.EvalSymlinks(p)
		if err == nil {
			return filepath.Join(append([]string{resolved}, rest...)...), nil
		}
		if !os.IsNotExist(err) {
			return "", stacktrace.Propagate(err, "failed to resolve '%s'", p)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return "", stacktrace.Propagate(err, "failed to resolve '%s'", p)
		}
		rest = append([]string{filepath.Base(p)}, rest...)
		p = parent
	}
}

// InstallResult says what Install changed.
type InstallResult struct {
	CreatedInit  bool // init.lua did not exist and was created holding only the block
	WroteLua     bool // agenc.lua was written (false when it already held these bytes)
	AddedInclude bool // the marker block was added to init.lua
}

// Install writes luaContent to agenc.lua beside initPath and adds the marker
// block to init.lua. Every check runs before the first write. Both files are
// written atomically (temp file, then rename), keeping an existing file's
// mode, or 0644 for a new one.
//
// The block is appended so that Uninstall can take it out again byte for
// byte: after a final newline it is "NL block NL"; after text with no final
// newline it is "NL NL block" with none, so the trailing-newline state is
// kept. NL is CRLF when the file already uses CRLF.
//
// A symlinked init.lua is never written through. If it already holds the
// block, only agenc.lua is written; otherwise Install refuses and prints the
// block for the user to add to the link's target. A symlinked agenc.lua is
// refused. A symlinked directory is followed.
func Install(initPath, luaContent string) (InstallResult, error) {
	var res InstallResult
	luaPath := filepath.Join(filepath.Dir(initPath), agencLuaFilename)

	initFile, err := statConfigFile(initPath)
	if err != nil {
		return res, err
	}
	newInit, add, err := withInclude(string(initFile.data), initFile.exists)
	if err != nil {
		return res, stacktrace.Propagate(err, "cannot add the AgenC block to '%s'", initPath)
	}
	if add && initFile.link {
		return res, stacktrace.NewError("'%s' is a symlink; AgenC does not write through it. Add these lines to the file it points to, then run agenc rex inject again:\n%s", initPath, markerBlock("\n"))
	}

	luaFile, err := statConfigFile(luaPath)
	if err != nil {
		return res, err
	}
	if luaFile.link {
		return res, stacktrace.NewError("'%s' is a symlink; AgenC does not write through it. Remove it, then run agenc rex inject again", luaPath)
	}
	if luaFile.exists && !strings.HasPrefix(string(luaFile.data), agencLuaHeader) {
		return res, stacktrace.NewError("'%s' exists and was not written by AgenC (it does not start with %q); move it aside, then run agenc rex inject again", luaPath, strings.TrimSpace(agencLuaHeader))
	}

	if !initFile.exists {
		if err := os.MkdirAll(filepath.Dir(initPath), 0o755); err != nil {
			return res, stacktrace.Propagate(err, "failed to create '%s'", filepath.Dir(initPath))
		}
	}
	if !luaFile.exists || string(luaFile.data) != luaContent {
		if err := writeFileAtomic(luaPath, []byte(luaContent), luaFile.perm); err != nil {
			return res, err
		}
		res.WroteLua = true
	}
	if add {
		if err := writeFileAtomic(initPath, []byte(newInit), initFile.perm); err != nil {
			return res, err
		}
		res.AddedInclude = true
		res.CreatedInit = !initFile.exists
	}
	return res, nil
}

// UninstallResult says what Uninstall changed.
type UninstallResult struct {
	RemovedInclude bool // the marker block was taken out of init.lua
	DeletedInit    bool // init.lua was deleted: inject created it and it held only the block
	RemovedLua     bool // agenc.lua was deleted
	ForeignLua     bool // an agenc.lua AgenC did not write was left in place
}

// Uninstall removes what Install added: the marker block, then agenc.lua.
// init.lua is deleted only when it is exactly the block Install creates, so
// a file the user had before inject, even an empty one, is restored rather
// than deleted. A symlinked init.lua holding the block is refused, because
// deleting agenc.lua while the block still requires it would break the config.
func Uninstall(initPath string) (UninstallResult, error) {
	var res UninstallResult
	luaPath := filepath.Join(filepath.Dir(initPath), agencLuaFilename)

	initFile, err := statConfigFile(initPath)
	if err != nil {
		return res, err
	}
	var newInit string
	var found, deleteInit bool
	if initFile.exists {
		newInit, found, deleteInit, err = withoutInclude(string(initFile.data))
		if err != nil {
			return res, stacktrace.Propagate(err, "cannot remove the AgenC block from '%s'", initPath)
		}
		if found && initFile.link {
			return res, stacktrace.NewError("'%s' is a symlink; AgenC does not write through it. Remove these lines from the file it points to, then run agenc rex uninject again:\n%s", initPath, markerBlock("\n"))
		}
	}

	luaFile, err := statConfigFile(luaPath)
	if err != nil {
		return res, err
	}
	ownLua := luaFile.exists && !luaFile.link && strings.HasPrefix(string(luaFile.data), agencLuaHeader)
	res.ForeignLua = luaFile.exists && !ownLua

	if found {
		if deleteInit {
			if err := os.Remove(initPath); err != nil {
				return res, stacktrace.Propagate(err, "failed to delete '%s'", initPath)
			}
			res.DeletedInit = true
		} else if err := writeFileAtomic(initPath, []byte(newInit), initFile.perm); err != nil {
			return res, err
		}
		res.RemovedInclude = true
	}
	if ownLua {
		if err := os.Remove(luaPath); err != nil {
			return res, stacktrace.Propagate(err, "failed to delete '%s'", luaPath)
		}
		res.RemovedLua = true
	}
	return res, nil
}

var errEditedMarker = errors.New("its AgenC markers are not exactly one block as AgenC writes it (edited, partial or duplicated); remove every AgenC marker line and the lines between them by hand")

func lineEnding(s string) string {
	if strings.Contains(s, "\r\n") {
		return "\r\n"
	}
	return "\n"
}

// markerPresent reports whether content holds AgenC's block. Each sentinel
// must appear exactly once, inside one intact block; anything else (a
// duplicated, partial or edited block) is errEditedMarker, because adding to
// it or removing one copy would leave a require AgenC cannot account for.
func markerPresent(content string) (bool, error) {
	begins, ends := strings.Count(content, sentinelBegin), strings.Count(content, sentinelEnd)
	if begins == 0 && ends == 0 {
		return false, nil
	}
	if begins != 1 || ends != 1 {
		return false, errEditedMarker
	}
	if !strings.Contains(content, markerBlock("\n")) && !strings.Contains(content, markerBlock("\r\n")) {
		return false, errEditedMarker
	}
	return true, nil
}

// withInclude returns content with the marker block added, and whether it
// added one. An intact block already present means no change.
func withInclude(content string, exists bool) (string, bool, error) {
	present, err := markerPresent(content)
	if err != nil {
		return "", false, err
	}
	if present {
		return content, false, nil
	}
	if !exists {
		return markerBlock("\n") + "\n", true, nil
	}
	nl := lineEnding(content)
	if content == "" || strings.HasSuffix(content, "\n") {
		return content + nl + markerBlock(nl) + nl, true, nil
	}
	return content + nl + nl + markerBlock(nl), true, nil
}

// withoutInclude inverts withInclude. It reports whether a block was found
// and whether the file is exactly the block withInclude creates, which is the
// only case in which the file should be deleted.
func withoutInclude(content string) (out string, found, deleteFile bool, err error) {
	present, err := markerPresent(content)
	if err != nil || !present {
		return content, false, false, err
	}
	for _, nl := range []string{"\n", "\r\n"} {
		b := markerBlock(nl)
		switch {
		case content == b+nl:
			return "", true, true, nil
		case strings.HasSuffix(content, nl+b+nl):
			return strings.TrimSuffix(content, nl+b+nl), true, false, nil
		case strings.HasSuffix(content, nl+nl+b):
			return strings.TrimSuffix(content, nl+nl+b), true, false, nil
		}
	}
	// The block is no longer at the end (the user added lines after it):
	// take out the block's lines and the blank line inject put before it.
	for _, nl := range []string{"\r\n", "\n"} {
		b := markerBlock(nl)
		i := strings.Index(content, b)
		if i < 0 {
			continue
		}
		before, after := content[:i], strings.TrimPrefix(content[i+len(b):], nl)
		if strings.HasSuffix(before, nl+nl) {
			before = strings.TrimSuffix(before, nl)
		}
		return before + after, true, false, nil
	}
	return "", false, false, errEditedMarker
}

// configFile is what Install and Uninstall need to know about one file.
type configFile struct {
	exists bool
	link   bool
	data   []byte // read through a symlink
	perm   os.FileMode
}

func statConfigFile(path string) (configFile, error) {
	f := configFile{perm: 0o644}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return f, nil
	}
	if err != nil {
		return f, stacktrace.Propagate(err, "failed to inspect '%s'", path)
	}
	f.exists = true
	f.link = info.Mode()&os.ModeSymlink != 0
	if !f.link {
		if !info.Mode().IsRegular() {
			return f, stacktrace.NewError("'%s' is not a regular file", path)
		}
		f.perm = info.Mode().Perm()
	}
	f.data, err = os.ReadFile(path)
	if err != nil {
		return f, stacktrace.Propagate(err, "failed to read '%s'", path)
	}
	return f, nil
}

// writeFileAtomic writes data to a temp file beside path, sets perm, and
// renames it over path, so a reader sees the old file or the new one.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return stacktrace.Propagate(err, "failed to create a temp file beside '%s'", path)
	}
	tmpPath := tmp.Name()
	cleanup := func(err error, format string) error {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return stacktrace.Propagate(err, format, path)
	}
	if _, err := tmp.Write(data); err != nil {
		return cleanup(err, "failed to write '%s'")
	}
	if err := tmp.Chmod(perm); err != nil {
		return cleanup(err, "failed to set the mode of '%s'")
	}
	if err := tmp.Sync(); err != nil {
		return cleanup(err, "failed to sync '%s'")
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return stacktrace.Propagate(err, "failed to close the temp file for '%s'", path)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return stacktrace.Propagate(err, "failed to replace '%s'", path)
	}
	return nil
}

// savedFile is a file's state before an install, for putting it back.
type savedFile struct {
	path string
	configFile
}

func saveFile(path string) (savedFile, error) {
	f, err := statConfigFile(path)
	return savedFile{path: path, configFile: f}, err
}

func (s savedFile) restore() error {
	switch {
	case s.link:
		return nil // never written through, so nothing to restore
	case !s.exists:
		if err := os.Remove(s.path); err != nil && !os.IsNotExist(err) {
			return stacktrace.Propagate(err, "failed to remove '%s'", s.path)
		}
		return nil
	default:
		return writeFileAtomic(s.path, s.data, s.perm)
	}
}

// ConfigTool runs the rex subcommands inject needs. Run receives the
// arguments after --autostart=false.
type ConfigTool struct {
	Available func() bool
	Run       func(args ...string) ([]byte, error)
}

// NewConfigTool runs the rex on PATH, always with --autostart=false, so AgenC
// never starts a Rex server. Each call is bounded by rexCallTimeout.
func NewConfigTool() ConfigTool {
	return ConfigTool{
		Available: func() bool {
			_, err := exec.LookPath("rex")
			return err == nil
		},
		Run: func(args ...string) ([]byte, error) {
			return runRex(nil, append([]string{"--autostart=false"}, args...)...)
		},
	}
}

// check runs rex config check on path and fails on any error-severity
// diagnostic, quoting each.
func (t ConfigTool) check(path string) error {
	out, runErr := t.Run("config", "check", path, "--json")
	var report struct {
		Diagnostics []struct {
			Severity string `json:"severity"`
			Source   string `json:"source"`
			Message  string `json:"message"`
		} `json:"diagnostics"`
	}
	if err := json.Unmarshal(out, &report); err != nil {
		if runErr != nil {
			return stacktrace.Propagate(runErr, "rex config check failed")
		}
		return stacktrace.Propagate(err, "failed to read rex config check's report")
	}
	var problems []string
	for _, d := range report.Diagnostics {
		if d.Severity != "error" {
			continue
		}
		if d.Source != "" {
			problems = append(problems, d.Source+": "+d.Message)
		} else {
			problems = append(problems, d.Message)
		}
	}
	if len(problems) > 0 {
		return stacktrace.NewError("rex config check reported errors: %s", strings.Join(problems, "; "))
	}
	if runErr != nil {
		return stacktrace.Propagate(runErr, "rex config check failed")
	}
	return nil
}

func (t ConfigTool) reload() error {
	if _, err := t.Run("config", "reload", "--json"); err != nil {
		return stacktrace.Propagate(err, "rex config reload failed")
	}
	return nil
}

// keymap asks the running server which config it read and how many of its
// bindings came from agenc.lua.
func (t ConfigTool) keymap() (configPath string, fromAgencLua int, err error) {
	out, err := t.Run("keymap", "--json")
	if err != nil {
		return "", 0, stacktrace.Propagate(err, "rex keymap failed")
	}
	var report struct {
		Config struct {
			Path string `json:"path"`
		} `json:"config"`
		Bindings []struct {
			Source string `json:"source"`
		} `json:"bindings"`
	}
	if err := json.Unmarshal(out, &report); err != nil {
		return "", 0, stacktrace.Propagate(err, "failed to read rex keymap's report")
	}
	for _, b := range report.Bindings {
		if strings.HasPrefix(b.Source, agencLuaFilename) {
			fromAgencLua++
		}
	}
	return report.Config.Path, fromAgencLua, nil
}

// missingDirs lists dir and each ancestor that does not exist yet, deepest
// first: the directories Install's MkdirAll would create.
func missingDirs(dir string) []string {
	var out []string
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Lstat(d); err == nil {
			return out
		}
		out = append(out, d)
		if filepath.Dir(d) == d {
			return out
		}
	}
}

// briefError is err's message chain on one line, with none of the Go stack
// frames stacktrace's default format adds.
func briefError(err error) string {
	return strings.Join(strings.Fields(fmt.Sprintf("%#s", err)), " ")
}

// InstallChecked runs Install, then rex config check on the installed
// init.lua. When the check fails, both files are put back as they were and
// the error says why; nothing is reloaded. checked is false when rex is not
// on PATH, in which case the files are installed unchecked.
func InstallChecked(initPath, luaContent string, tool ConfigTool) (res InstallResult, checked bool, err error) {
	dir := filepath.Dir(initPath)
	createdDirs := missingDirs(dir)
	savedInit, err := saveFile(initPath)
	if err != nil {
		return res, false, err
	}
	savedLua, err := saveFile(filepath.Join(dir, agencLuaFilename))
	if err != nil {
		return res, false, err
	}
	restore := func(cause error) error {
		errs := []error{savedInit.restore(), savedLua.restore()}
		for _, d := range createdDirs {
			_ = os.Remove(d) // deepest first; only removes an empty directory
		}
		var restoreFailures []string
		for _, e := range errs {
			if e != nil {
				restoreFailures = append(restoreFailures, briefError(e))
			}
		}
		if len(restoreFailures) > 0 {
			return stacktrace.NewError("%s; and restoring the previous files failed (%s), so your Rex config may be modified: check '%s' and '%s'",
				briefError(cause), strings.Join(restoreFailures, "; "), initPath, filepath.Join(dir, agencLuaFilename))
		}
		return stacktrace.Propagate(cause, "the previous files in '%s' were put back and Rex was not reloaded", dir)
	}

	res, err = Install(initPath, luaContent)
	if err != nil {
		if res.WroteLua || res.AddedInclude {
			return res, false, restore(err)
		}
		return res, false, err
	}
	if !tool.Available() {
		return res, false, nil
	}
	if err := tool.check(initPath); err != nil {
		return res, false, restore(err)
	}
	return res, true, nil
}

// luaParams builds agenc.lua's constants and bindings from the current
// config. The agenc path and PATH are this process's, because the Rex server
// runs actions with only its own minimal PATH. EDITOR is this process's too:
// a Rex split never carries the user's, so Side Draft would not find it.
func luaParams(agencDirpath string) (LuaParams, []string, error) {
	agencPath, err := os.Executable()
	if err != nil {
		return LuaParams{}, nil, stacktrace.Propagate(err, "failed to locate the agenc binary")
	}
	path := os.Getenv("PATH")
	if path == "" {
		path = rexServerPATH
	}
	p := LuaParams{AgencPath: agencPath, PATH: path, AgencDirpath: luaAgencDirpath(agencDirpath), TestEnv: config.IsTestEnv(), Editor: os.Getenv("EDITOR")}
	skipped, err := applyConfigToLuaParams(&p, agencDirpath)
	if err != nil {
		return LuaParams{}, nil, err
	}
	return p, skipped, nil
}

// luaAgencDirpath is the AGENC_DIRPATH agenc.lua carries: none for the
// default directory.
func luaAgencDirpath(agencDirpath string) string {
	if config.GetNamespaceSuffix(agencDirpath) != "" {
		return agencDirpath
	}
	return ""
}

// applyConfigToLuaParams sets p's bindings and create commands from
// agencDirpath's config, the parts of agenc.lua that follow config.yml, and
// returns the reason for each key it could not bind.
func applyConfigToLuaParams(p *LuaParams, agencDirpath string) ([]string, error) {
	bindings, skipped, err := luaBindings(agencDirpath)
	if err != nil {
		return nil, err
	}
	cfg, _, err := config.ReadAgencConfig(agencDirpath)
	if err != nil {
		return nil, stacktrace.Propagate(err, "failed to read the AgenC config")
	}
	p.Bindings = bindings
	p.CreateCommands = CreateCommandNames(cfg.GetResolvedPaletteCommands())
	return skipped, nil
}

// luaBindings is agenc.lua's bindings for agencDirpath's config, with the
// reason for each key it could not bind.
func luaBindings(agencDirpath string) ([]LuaBinding, []string, error) {
	cfg, _, err := config.ReadAgencConfig(agencDirpath)
	if err != nil {
		return nil, nil, stacktrace.Propagate(err, "failed to read the AgenC config")
	}
	supported := func(c config.ResolvedPaletteCommand) bool { return PlanFor(c).Kind != PlanUnsupported }
	bindings, skipped := BuildLuaBindings(cfg.GetPaletteTmuxKeybinding(), cfg.GetResolvedPaletteCommands(), supported)
	return bindings, skipped, nil
}

// BuildAgencLua generates agenc.lua for agencDirpath's config, with the
// reason for each palette key it could not bind.
func BuildAgencLua(agencDirpath string) (string, []string, error) {
	p, skipped, err := luaParams(agencDirpath)
	if err != nil {
		return "", nil, err
	}
	return GenerateAgencLua(p), skipped, nil
}

// pinnedParams reads the agenc path, PATH, AGENC_DIRPATH, AGENC_TEST_ENV and EDITOR that
// GenerateAgencLua wrote into an installed agenc.lua. It accepts only the
// exact lines the generator emits.
func pinnedParams(lua string) (LuaParams, bool) {
	var p LuaParams
	var gotAgenc, gotEnv bool
	for _, line := range strings.Split(lua, "\n") {
		if rest, ok := strings.CutPrefix(line, "local agenc = "); ok && !gotAgenc {
			v, r, ok := parseLuaString(rest)
			if !ok || r != "" || v == "" {
				return p, false
			}
			p.AgencPath, gotAgenc = v, true
		} else if rest, ok := strings.CutPrefix(line, "local env = {PATH = "); ok && !gotEnv {
			if !parsePinnedEnv(rest, &p) {
				return p, false
			}
			gotEnv = true
		}
	}
	return p, gotAgenc && gotEnv
}

// parsePinnedEnv reads the env table's entries after "local env = {PATH = "
// into p, in the order GenerateAgencLua writes them, and reports whether the
// line held exactly that.
func parsePinnedEnv(rest string, p *LuaParams) bool {
	v, r, ok := parseLuaString(rest)
	if !ok {
		return false
	}
	p.PATH = v
	if d, ok := strings.CutPrefix(r, ", AGENC_DIRPATH = "); ok {
		if p.AgencDirpath, r, ok = parseLuaString(d); !ok || p.AgencDirpath == "" {
			return false
		}
	}
	if t, ok := strings.CutPrefix(r, ", "+config.TestEnvVar+" = "); ok {
		v, r2, ok := parseLuaString(t)
		if !ok || v != "1" {
			return false
		}
		p.TestEnv, r = true, r2
	}
	if e, ok := strings.CutPrefix(r, ", EDITOR = "); ok {
		if p.Editor, r, ok = parseLuaString(e); !ok || p.Editor == "" {
			return false
		}
	}
	return r == "}"
}

// parseLuaString reads one literal in luaString's form from the start of s
// and returns its value and the text after it.
func parseLuaString(s string) (val, rest string, ok bool) {
	if !strings.HasPrefix(s, `"`) {
		return "", "", false
	}
	var b []byte
	for i := 1; i < len(s); {
		c := s[i]
		switch {
		case c == '"':
			return string(b), s[i+1:], true
		case c == '\\':
			if i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '\\') {
				b = append(b, s[i+1])
				i += 2
				continue
			}
			if i+4 > len(s) {
				return "", "", false
			}
			n := 0
			for _, d := range s[i+1 : i+4] {
				if d < '0' || d > '9' {
					return "", "", false
				}
				n = n*10 + int(d-'0')
			}
			if n > 255 {
				return "", "", false
			}
			b = append(b, byte(n))
			i += 4
		case c < 0x20 || c > 0x7e:
			return "", "", false
		default:
			b = append(b, c)
			i++
		}
	}
	return "", "", false
}

// describeBindings is one line per binding, in order, saying what its key does.
func describeBindings(bindings []LuaBinding) []string {
	lines := make([]string, 0, len(bindings))
	for _, b := range bindings {
		if b.Command == "" {
			lines = append(lines, fmt.Sprintf("  %s  opens the AgenC command palette", b.RexKey))
		} else {
			lines = append(lines, fmt.Sprintf("  %s  runs the %s palette command", b.RexKey, b.Command))
		}
	}
	return lines
}

// Inject installs agenc.lua and the marker block, checks them, and outside
// the test environment reloads Rex and confirms through rex keymap that the
// server picked them up. Progress goes to w.
func Inject(w io.Writer, initPath, agencDirpath string, tool ConfigTool) error {
	if err := GuardTestEnv(initPath, agencDirpath); err != nil {
		return err
	}
	p, skipped, err := luaParams(agencDirpath)
	if err != nil {
		return err
	}
	for _, s := range skipped {
		fmt.Fprintf(w, "Skipped %s\n", s)
	}
	res, checked, err := InstallChecked(initPath, GenerateAgencLua(p), tool)
	if err != nil {
		return err
	}
	luaPath := filepath.Join(filepath.Dir(initPath), agencLuaFilename)
	if res.WroteLua {
		fmt.Fprintf(w, "Wrote %s (%d bindings)\n", luaPath, len(p.Bindings))
	} else {
		fmt.Fprintf(w, "%s is already up to date (%d bindings)\n", luaPath, len(p.Bindings))
	}
	if len(p.Bindings) > 0 {
		fmt.Fprintln(w, "These keys now run AgenC in every Rex terminal, not only AgenC's, so they no longer reach the program running there (for example a shell's Ctrl+P and Ctrl+N history keys):")
		for _, line := range describeBindings(p.Bindings) {
			fmt.Fprintln(w, line)
		}
	}
	switch {
	case res.CreatedInit:
		fmt.Fprintf(w, "Created %s holding only the AgenC block\n", initPath)
	case res.AddedInclude:
		fmt.Fprintf(w, "Added the AgenC block to %s\n", initPath)
	default:
		fmt.Fprintf(w, "The AgenC block is already in %s\n", initPath)
	}
	if !checked {
		fmt.Fprintln(w, "Warning: rex is not on PATH, so the config was not checked and Rex was not reloaded")
		return nil
	}
	fmt.Fprintf(w, "Checked %s with rex config check\n", initPath)
	if config.IsTestEnv() {
		fmt.Fprintf(w, "Did not reload Rex: %s is set\n", config.TestEnvVar)
		return nil
	}
	if err := tool.reload(); err != nil {
		fmt.Fprintf(w, "Warning: %v\nThe files are installed; Rex reads them when its server next starts.\n", err)
		return nil
	}
	fmt.Fprintln(w, "Reloaded the Rex config")
	serverPath, n, err := tool.keymap()
	switch {
	case err != nil:
		fmt.Fprintf(w, "Warning: could not confirm the bindings: %v\n", err)
	case serverPath != "" && !samePath(serverPath, initPath):
		fmt.Fprintf(w, "Warning: the Rex server reads %s, not %s. Check REX_CONFIG in the Rex server's environment.\n", serverPath, initPath)
	case n == 0 && len(p.Bindings) > 0:
		fmt.Fprintln(w, "Warning: rex keymap shows no binding from agenc.lua, so the server may read another config. Check REX_CONFIG in the Rex server's environment.")
	default:
		fmt.Fprintf(w, "Rex reports %d bindings from agenc.lua\n", n)
	}
	return nil
}

// Uninject removes what Inject added and, outside the test environment,
// reloads Rex.
func Uninject(w io.Writer, initPath, agencDirpath string, tool ConfigTool) error {
	if err := GuardTestEnv(initPath, agencDirpath); err != nil {
		return err
	}
	res, err := Uninstall(initPath)
	if err != nil {
		return err
	}
	luaPath := filepath.Join(filepath.Dir(initPath), agencLuaFilename)
	removedDir := false
	if res.RemovedInclude || res.RemovedLua {
		removedDir = removeEmptyConfigDir(filepath.Dir(initPath))
	}
	switch {
	case res.DeletedInit:
		fmt.Fprintf(w, "Deleted %s: inject created it and it held only the AgenC block\n", initPath)
	case res.RemovedInclude:
		fmt.Fprintf(w, "Removed the AgenC block from %s\n", initPath)
	default:
		fmt.Fprintf(w, "No AgenC block in %s\n", initPath)
	}
	switch {
	case res.RemovedLua:
		fmt.Fprintf(w, "Deleted %s\n", luaPath)
	case res.ForeignLua:
		fmt.Fprintf(w, "Left %s in place: AgenC did not write it\n", luaPath)
	}
	if removedDir {
		fmt.Fprintf(w, "Removed the empty directory %s\n", filepath.Dir(initPath))
	}
	if !res.RemovedInclude && !res.RemovedLua {
		fmt.Fprintln(w, "Nothing to uninject")
		return nil
	}
	if config.IsTestEnv() {
		fmt.Fprintf(w, "Did not reload Rex: %s is set\n", config.TestEnvVar)
		return nil
	}
	if !tool.Available() {
		fmt.Fprintln(w, "Warning: rex is not on PATH, so Rex was not reloaded")
		return nil
	}
	if err := tool.reload(); err != nil {
		fmt.Fprintf(w, "Warning: %v\n", err)
		return nil
	}
	fmt.Fprintln(w, "Reloaded the Rex config")
	if _, n, err := tool.keymap(); err == nil && n > 0 {
		fmt.Fprintf(w, "Warning: rex keymap still shows %d bindings from agenc.lua\n", n)
	}
	return nil
}

// removeEmptyConfigDir removes dir only when it is a real directory (a
// symlink to one is the user's, and os.Remove would unlink it whatever the
// target holds) and empty; os.Remove refuses a non-empty directory.
func removeEmptyConfigDir(dir string) bool {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	return os.Remove(dir) == nil
}

func samePath(a, b string) bool {
	clean := func(p string) string {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return filepath.Clean(p)
	}
	return clean(a) == clean(b)
}

// RefreshIfInstalled regenerates agenc.lua's bindings after a keybinding
// config change, checks it and reloads Rex. The agenc path, PATH and
// AGENC_DIRPATH are read back from the installed agenc.lua, never taken from
// the caller: any binary running a config command (a dev build, a cron
// mission's minimal PATH) must not be able to re-pin what Rex executes. Only
// agenc rex inject pins them; a file whose values cannot be read is refused. It does nothing unless AgenC's block is in the
// Rex config, and under the test environment it does nothing for a config
// outside agencDirpath. It refuses an agenc.lua generated for another AgenC
// directory, so a second install cannot take over the first one's keys.
func RefreshIfInstalled(agencDirpath string) error {
	initPath, err := CurrentRexConfigFilepath()
	if err != nil {
		return err
	}
	return refreshIfInstalled(initPath, agencDirpath, NewConfigTool())
}

// Installed reports whether AgenC's block is in the Rex config. Like
// RefreshIfInstalled it looks only at a config the test environment allows,
// and treats an unreadable one as not installed.
func Installed(agencDirpath string) bool {
	initPath, err := CurrentRexConfigFilepath()
	if err != nil || GuardTestEnv(initPath, agencDirpath) != nil {
		return false
	}
	content, err := os.ReadFile(initPath)
	return err == nil && strings.Contains(string(content), sentinelBegin)
}

func refreshIfInstalled(initPath, agencDirpath string, tool ConfigTool) error {
	if GuardTestEnv(initPath, agencDirpath) != nil {
		return nil
	}
	content, err := os.ReadFile(initPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return stacktrace.Propagate(err, "failed to read '%s'", initPath)
	}
	if !strings.Contains(string(content), sentinelBegin) {
		return nil
	}
	luaPath := filepath.Join(filepath.Dir(initPath), agencLuaFilename)
	existing, err := os.ReadFile(luaPath)
	if err != nil || !strings.HasPrefix(string(existing), agencLuaHeader) {
		return stacktrace.NewError("there is no AgenC-written '%s' to refresh; run agenc rex inject", luaPath)
	}
	p, ok := pinnedParams(string(existing))
	if !ok {
		return stacktrace.NewError("cannot read the pinned agenc path and PATH from '%s'; run agenc rex inject to rewrite it", luaPath)
	}
	if p.AgencDirpath != luaAgencDirpath(agencDirpath) {
		return stacktrace.NewError("'%s' belongs to another AgenC directory; run agenc rex inject to make it this one's", luaPath)
	}
	if _, err := applyConfigToLuaParams(&p, agencDirpath); err != nil {
		return err
	}
	_, checked, err := InstallChecked(initPath, GenerateAgencLua(p), tool)
	if err != nil || !checked || config.IsTestEnv() {
		return err
	}
	return tool.reload()
}
