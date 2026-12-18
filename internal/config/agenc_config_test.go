package config

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
)

func TestValidateSleepMode(t *testing.T) {
	tests := []struct {
		name      string
		yaml      string
		wantErr   bool
		errSubstr string
	}{
		{
			name:    "no sleepMode section",
			yaml:    "{}",
			wantErr: false,
		},
		{
			name: "valid sleep mode with one window",
			yaml: `
sleepMode:
  windows:
    - days: [mon, tue, wed, thu, fri]
      start: "23:00"
      end: "07:00"
`,
			wantErr: false,
		},
		{
			name: "invalid day name",
			yaml: `
sleepMode:
  windows:
    - days: [monday]
      start: "23:00"
      end: "07:00"
`,
			wantErr:   true,
			errSubstr: "invalid day",
		},
		{
			name: "start equals end",
			yaml: `
sleepMode:
  windows:
    - days: [mon]
      start: "08:00"
      end: "08:00"
`,
			wantErr:   true,
			errSubstr: "start and end must differ",
		},
		{
			name: "empty windows list",
			yaml: `
sleepMode:
  windows: []
`,
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpDir := t.TempDir()
			writeConfigYAML(t, tmpDir, tt.yaml)

			_, _, err := ReadAgencConfig(tmpDir)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if tt.errSubstr != "" && !strings.Contains(err.Error(), tt.errSubstr) {
					t.Errorf("expected error containing %q, got: %v", tt.errSubstr, err)
				}
			} else {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
			}
		})
	}
}

func TestReadWriteAgencConfig(t *testing.T) {
	tmpDir := t.TempDir()
	configDirpath := filepath.Join(tmpDir, ConfigDirname)
	if err := os.MkdirAll(configDirpath, 0755); err != nil {
		t.Fatal(err)
	}

	cfg := &AgencConfig{
		RepoConfigs: map[string]RepoConfig{
			"github.com/owner/repo1": {AlwaysSynced: true},
			"github.com/owner/repo2": {AlwaysSynced: true, Emoji: "🔥"},
		},
	}

	if err := WriteAgencConfig(tmpDir, cfg, nil); err != nil {
		t.Fatalf("WriteAgencConfig failed: %v", err)
	}

	got, _, err := ReadAgencConfig(tmpDir)
	if err != nil {
		t.Fatalf("ReadAgencConfig failed: %v", err)
	}

	if len(got.RepoConfigs) != 2 {
		t.Fatalf("expected 2 repo configs, got %d", len(got.RepoConfigs))
	}

	rc1, ok := got.RepoConfigs["github.com/owner/repo1"]
	if !ok {
		t.Fatal("expected repo1 to exist in RepoConfigs")
	}
	if !rc1.AlwaysSynced {
		t.Error("expected repo1 to have alwaysSynced=true")
	}

	rc2, ok := got.RepoConfigs["github.com/owner/repo2"]
	if !ok {
		t.Fatal("expected repo2 to exist in RepoConfigs")
	}
	if rc2.Emoji != "🔥" {
		t.Errorf("expected repo2 emoji '🔥', got '%s'", rc2.Emoji)
	}
}

func TestReadAgencConfig_MissingFile(t *testing.T) {
	tmpDir := t.TempDir()

	cfg, _, err := ReadAgencConfig(tmpDir)
	if err != nil {
		t.Fatalf("ReadAgencConfig failed for missing file: %v", err)
	}
	if len(cfg.RepoConfigs) != 0 {
		t.Errorf("expected empty repo configs, got %d", len(cfg.RepoConfigs))
	}
}

func TestReadAgencConfig_EmptyFile(t *testing.T) {
	tmpDir := t.TempDir()
	configDirpath := filepath.Join(tmpDir, ConfigDirname)
	if err := os.MkdirAll(configDirpath, 0755); err != nil {
		t.Fatal(err)
	}

	configFilepath := filepath.Join(configDirpath, ConfigFilename)
	if err := os.WriteFile(configFilepath, []byte(""), 0644); err != nil {
		t.Fatal(err)
	}

	cfg, _, err := ReadAgencConfig(tmpDir)
	if err != nil {
		t.Fatalf("ReadAgencConfig failed for empty file: %v", err)
	}
	if len(cfg.RepoConfigs) != 0 {
		t.Errorf("expected empty repo configs, got %d", len(cfg.RepoConfigs))
	}
}

func TestReadAgencConfig_NonCanonicalRepoConfig(t *testing.T) {
	tmpDir := t.TempDir()
	writeConfigYAML(t, tmpDir, `
repoConfig:
  owner/repo:
    alwaysSynced: true
`)

	_, _, err := ReadAgencConfig(tmpDir)
	if err == nil {
		t.Fatal("expected error for non-canonical repo config key, got nil")
	}
}

func TestWriteReadPreservesComments(t *testing.T) {
	tmpDir := t.TempDir()
	configDirpath := filepath.Join(tmpDir, ConfigDirname)
	if err := os.MkdirAll(configDirpath, 0755); err != nil {
		t.Fatal(err)
	}

	// Write a config file with comments via raw YAML
	configFilepath := filepath.Join(configDirpath, ConfigFilename)
	rawYAML := `# Top-level config comment
repoConfig:
  github.com/owner/repo1: # this is a synced repo
    alwaysSynced: true
`
	if err := os.WriteFile(configFilepath, []byte(rawYAML), 0644); err != nil {
		t.Fatal(err)
	}

	// Read with comment preservation
	cfg, cm, err := ReadAgencConfig(tmpDir)
	if err != nil {
		t.Fatalf("ReadAgencConfig failed: %v", err)
	}

	// Write back with the comment map
	if err := WriteAgencConfig(tmpDir, cfg, cm); err != nil {
		t.Fatalf("WriteAgencConfig failed: %v", err)
	}

	// Read the raw output and verify comments survived
	data, err := os.ReadFile(configFilepath)
	if err != nil {
		t.Fatalf("failed to read written config: %v", err)
	}

	output := string(data)
	if !strings.Contains(output, "this is a synced repo") {
		t.Errorf("inline comment was not preserved in round-trip; output:\n%s", output)
	}
}

func TestEnsureConfigFile(t *testing.T) {
	tmpDir := t.TempDir()
	configDirpath := filepath.Join(tmpDir, ConfigDirname)
	if err := os.MkdirAll(configDirpath, 0755); err != nil {
		t.Fatal(err)
	}

	configFilepath := filepath.Join(configDirpath, ConfigFilename)

	// File should not exist yet
	if _, err := os.Stat(configFilepath); !os.IsNotExist(err) {
		t.Fatal("config file should not exist before EnsureConfigFile")
	}

	// Create it
	if err := EnsureConfigFile(tmpDir); err != nil {
		t.Fatalf("EnsureConfigFile failed: %v", err)
	}

	data, err := os.ReadFile(configFilepath)
	if err != nil {
		t.Fatalf("failed to read config file: %v", err)
	}
	expected := "{}\n"
	if string(data) != expected {
		t.Errorf("expected %q, got %q", expected, string(data))
	}

	// Calling again should be a no-op (file already exists)
	if err := EnsureConfigFile(tmpDir); err != nil {
		t.Fatalf("EnsureConfigFile (second call) failed: %v", err)
	}

	data2, err := os.ReadFile(configFilepath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data2) != expected {
		t.Errorf("file was modified by second EnsureConfigFile call")
	}
}

// --- RepoConfig tests ---

func TestRepoConfig_FromYAML(t *testing.T) {
	tmpDir := t.TempDir()
	writeConfigYAML(t, tmpDir, `
repoConfig:
  github.com/owner/repo1:
    alwaysSynced: true
  github.com/owner/repo2:
    alwaysSynced: true
    emoji: "🚀"
`)

	cfg, _, err := ReadAgencConfig(tmpDir)
	if err != nil {
		t.Fatalf("ReadAgencConfig failed: %v", err)
	}

	if len(cfg.RepoConfigs) != 2 {
		t.Fatalf("expected 2 repo configs, got %d", len(cfg.RepoConfigs))
	}

	rc1 := cfg.RepoConfigs["github.com/owner/repo1"]
	if !rc1.AlwaysSynced {
		t.Error("expected repo1 to have alwaysSynced=true")
	}
	if rc1.Emoji != "" {
		t.Errorf("expected empty emoji for repo1, got '%s'", rc1.Emoji)
	}

	rc2 := cfg.RepoConfigs["github.com/owner/repo2"]
	if !rc2.AlwaysSynced {
		t.Error("expected repo2 to have alwaysSynced=true")
	}
	if rc2.Emoji != "🚀" {
		t.Errorf("expected '🚀' emoji for repo2, got '%s'", rc2.Emoji)
	}
}

func TestRepoConfig_GetRepoEmoji(t *testing.T) {
	cfg := &AgencConfig{
		RepoConfigs: map[string]RepoConfig{
			"github.com/owner/repo1": {Emoji: "🔥"},
			"github.com/owner/repo2": {},
		},
	}

	if got := cfg.GetRepoEmoji("github.com/owner/repo1"); got != "🔥" {
		t.Errorf("expected '🔥', got '%s'", got)
	}
	if got := cfg.GetRepoEmoji("github.com/owner/repo2"); got != "" {
		t.Errorf("expected empty string for repo without emoji, got '%s'", got)
	}
	if got := cfg.GetRepoEmoji("github.com/owner/nonexistent"); got != "" {
		t.Errorf("expected empty string for nonexistent repo, got '%s'", got)
	}
}

func TestRepoConfig_GetRepoTitle(t *testing.T) {
	cfg := &AgencConfig{
		RepoConfigs: map[string]RepoConfig{
			"github.com/owner/repo1": {Title: "My App"},
			"github.com/owner/repo2": {},
		},
	}

	if got := cfg.GetRepoTitle("github.com/owner/repo1"); got != "My App" {
		t.Errorf("expected 'My App', got '%s'", got)
	}
	if got := cfg.GetRepoTitle("github.com/owner/repo2"); got != "" {
		t.Errorf("expected empty string for repo without title, got '%s'", got)
	}
	if got := cfg.GetRepoTitle("github.com/owner/nonexistent"); got != "" {
		t.Errorf("expected empty string for nonexistent repo, got '%s'", got)
	}
}

func TestRepoConfig_GetRepoDescription(t *testing.T) {
	cfg := &AgencConfig{
		RepoConfigs: map[string]RepoConfig{
			"github.com/owner/repo1": {Description: "The AgenC orchestration system"},
			"github.com/owner/repo2": {},
		},
	}

	if got := cfg.GetRepoDescription("github.com/owner/repo1"); got != "The AgenC orchestration system" {
		t.Errorf("expected 'The AgenC orchestration system', got '%s'", got)
	}
	if got := cfg.GetRepoDescription("github.com/owner/repo2"); got != "" {
		t.Errorf("expected empty string for repo without description, got '%s'", got)
	}
	if got := cfg.GetRepoDescription("github.com/owner/nonexistent"); got != "" {
		t.Errorf("expected empty string for nonexistent repo, got '%s'", got)
	}
}

func TestRepoConfig_GetAllSyncedRepos(t *testing.T) {
	cfg := &AgencConfig{
		RepoConfigs: map[string]RepoConfig{
			"github.com/owner/repo1": {AlwaysSynced: true},
			"github.com/owner/repo2": {AlwaysSynced: false},
			"github.com/owner/repo3": {AlwaysSynced: true, Emoji: "🎯"},
		},
	}

	synced := cfg.GetAllSyncedRepos()
	if len(synced) != 2 {
		t.Fatalf("expected 2 synced repos, got %d", len(synced))
	}
	// Sorted alphabetically
	if synced[0] != "github.com/owner/repo1" {
		t.Errorf("expected repo1, got '%s'", synced[0])
	}
	if synced[1] != "github.com/owner/repo3" {
		t.Errorf("expected repo3, got '%s'", synced[1])
	}
}

func TestRepoConfig_RoundTrip(t *testing.T) {
	tmpDir := t.TempDir()
	configDirpath := filepath.Join(tmpDir, ConfigDirname)
	if err := os.MkdirAll(configDirpath, 0755); err != nil {
		t.Fatal(err)
	}

	cfg := &AgencConfig{
		RepoConfigs: map[string]RepoConfig{
			"github.com/owner/repo1": {AlwaysSynced: true, Emoji: "🔥"},
			"github.com/owner/repo2": {AlwaysSynced: true},
		},
	}

	if err := WriteAgencConfig(tmpDir, cfg, nil); err != nil {
		t.Fatalf("WriteAgencConfig failed: %v", err)
	}

	got, _, err := ReadAgencConfig(tmpDir)
	if err != nil {
		t.Fatalf("ReadAgencConfig failed: %v", err)
	}

	if len(got.RepoConfigs) != 2 {
		t.Fatalf("expected 2 repo configs, got %d", len(got.RepoConfigs))
	}

	rc1 := got.RepoConfigs["github.com/owner/repo1"]
	if !rc1.AlwaysSynced {
		t.Error("expected repo1 alwaysSynced=true")
	}
	if rc1.Emoji != "🔥" {
		t.Errorf("expected '🔥', got '%s'", rc1.Emoji)
	}

	rc2 := got.RepoConfigs["github.com/owner/repo2"]
	if !rc2.AlwaysSynced {
		t.Error("expected repo2 alwaysSynced=true")
	}
	if rc2.Emoji != "" {
		t.Errorf("expected empty emoji, got '%s'", rc2.Emoji)
	}
}

func TestRepoConfig_SetAndRemove(t *testing.T) {
	cfg := &AgencConfig{}

	cfg.SetRepoConfig("github.com/owner/repo1", RepoConfig{AlwaysSynced: true})
	if len(cfg.RepoConfigs) != 1 {
		t.Fatalf("expected 1 repo config, got %d", len(cfg.RepoConfigs))
	}

	if !cfg.IsAlwaysSynced("github.com/owner/repo1") {
		t.Error("expected repo1 to be always synced")
	}

	// Remove it
	removed := cfg.RemoveRepoConfig("github.com/owner/repo1")
	if !removed {
		t.Error("expected RemoveRepoConfig to return true")
	}
	if len(cfg.RepoConfigs) != 0 {
		t.Fatalf("expected 0 repo configs after remove, got %d", len(cfg.RepoConfigs))
	}

	// Removing again should be a no-op
	removed = cfg.RemoveRepoConfig("github.com/owner/repo1")
	if removed {
		t.Error("expected RemoveRepoConfig to return false for nonexistent repo")
	}
}

func TestRepoConfig_SetAlwaysSynced(t *testing.T) {
	cfg := &AgencConfig{}

	cfg.SetAlwaysSynced("github.com/owner/repo1", true)
	if !cfg.IsAlwaysSynced("github.com/owner/repo1") {
		t.Error("expected repo1 to be always synced after SetAlwaysSynced(true)")
	}

	// Set to false
	cfg.SetAlwaysSynced("github.com/owner/repo1", false)
	if cfg.IsAlwaysSynced("github.com/owner/repo1") {
		t.Error("expected repo1 to not be always synced after SetAlwaysSynced(false)")
	}

	// Existing emoji should be preserved
	cfg.SetRepoConfig("github.com/owner/repo2", RepoConfig{Emoji: "🎯"})
	cfg.SetAlwaysSynced("github.com/owner/repo2", true)
	rc, _ := cfg.GetRepoConfig("github.com/owner/repo2")
	if rc.Emoji != "🎯" {
		t.Errorf("expected emoji '🎯' preserved, got '%s'", rc.Emoji)
	}
	if !rc.AlwaysSynced {
		t.Error("expected alwaysSynced=true")
	}
}

func TestIsCanonicalRepoName(t *testing.T) {
	if !IsCanonicalRepoName("github.com/owner/repo") {
		t.Error("expected github.com/owner/repo to be canonical")
	}
	if IsCanonicalRepoName("owner/repo") {
		t.Error("expected owner/repo to not be canonical")
	}
	if IsCanonicalRepoName("") {
		t.Error("expected empty string to not be canonical")
	}
}

// --- Palette commands tests ---

func writeConfigYAML(t *testing.T, tmpDir string, content string) {
	t.Helper()
	configDirpath := filepath.Join(tmpDir, ConfigDirname)
	if err := os.MkdirAll(configDirpath, 0755); err != nil {
		t.Fatal(err)
	}
	configFilepath := filepath.Join(configDirpath, ConfigFilename)
	if err := os.WriteFile(configFilepath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestPaletteCommands_BuiltinDefaults(t *testing.T) {
	tmpDir := t.TempDir()
	writeConfigYAML(t, tmpDir, "{}")

	cfg, _, err := ReadAgencConfig(tmpDir)
	if err != nil {
		t.Fatalf("ReadAgencConfig failed: %v", err)
	}

	resolved := cfg.GetResolvedPaletteCommands()

	// All builtins should be present
	builtinNames := make(map[string]bool)
	for _, cmd := range resolved {
		builtinNames[cmd.Name] = true
	}
	for _, name := range builtinPaletteCommandOrder {
		if !builtinNames[name] {
			t.Errorf("expected builtin '%s' to be present in resolved commands", name)
		}
	}

	// Check specific defaults
	foundShowNotifications := false
	foundNewMission := false
	for _, cmd := range resolved {
		if cmd.Name == "showNotifications" {
			foundShowNotifications = true
			if cmd.Title != "🔔  Notification Center" {
				t.Errorf("expected showNotifications title '🔔  Notification Center', got '%s'", cmd.Title)
			}
			if cmd.TmuxKeybinding != "-n C-n" {
				t.Errorf("expected showNotifications keybinding '-n C-n', got '%s'", cmd.TmuxKeybinding)
			}
			if !cmd.IsBuiltin {
				t.Error("expected showNotifications to be marked as builtin")
			}
		}
		if cmd.Name == "newMission" {
			foundNewMission = true
			if cmd.Title != "🚀  New Mission" {
				t.Errorf("expected newMission title '🚀  New Mission', got '%s'", cmd.Title)
			}
			if cmd.TmuxKeybinding != "" {
				t.Errorf("expected newMission to have no default keybinding, got '%s'", cmd.TmuxKeybinding)
			}
			if !cmd.IsBuiltin {
				t.Error("expected newMission to be marked as builtin")
			}
		}
	}
	if !foundShowNotifications {
		t.Error("expected showNotifications to appear in resolved commands")
	}
	if !foundNewMission {
		t.Error("expected newMission to appear in resolved commands")
	}
}

func TestPaletteCommands_BuiltinOverride(t *testing.T) {
	tmpDir := t.TempDir()
	writeConfigYAML(t, tmpDir, `
paletteCommands:
  showNotifications:
    tmuxKeybinding: "C-j"
`)

	cfg, _, err := ReadAgencConfig(tmpDir)
	if err != nil {
		t.Fatalf("ReadAgencConfig failed: %v", err)
	}

	resolved := cfg.GetResolvedPaletteCommands()
	for _, cmd := range resolved {
		if cmd.Name == "showNotifications" {
			if cmd.TmuxKeybinding != "C-j" {
				t.Errorf("expected overridden keybinding 'C-j', got '%s'", cmd.TmuxKeybinding)
			}
			// Title should keep the default
			if cmd.Title != "🔔  Notification Center" {
				t.Errorf("expected default title '🔔  Notification Center', got '%s'", cmd.Title)
			}
			if !cmd.IsBuiltin {
				t.Error("expected showNotifications to be marked as builtin")
			}
			return
		}
	}
	t.Error("showNotifications not found in resolved commands")
}

func TestPaletteCommands_BuiltinClearKeybinding(t *testing.T) {
	tmpDir := t.TempDir()
	// showNotifications has a default keybinding of "-n C-n"; clearing it should
	// produce an empty keybinding in the resolved output.
	writeConfigYAML(t, tmpDir, `
paletteCommands:
  showNotifications:
    tmuxKeybinding: ""
`)

	cfg, _, err := ReadAgencConfig(tmpDir)
	if err != nil {
		t.Fatalf("ReadAgencConfig failed: %v", err)
	}

	// The override entry should persist (not be cleaned up as empty)
	override, exists := cfg.PaletteCommands["showNotifications"]
	if !exists {
		t.Fatal("expected showNotifications override to exist in config")
	}
	if override.TmuxKeybinding == nil {
		t.Fatal("expected TmuxKeybinding to be non-nil (explicitly set to empty)")
	}
	if *override.TmuxKeybinding != "" {
		t.Errorf("expected TmuxKeybinding to be empty string, got '%s'", *override.TmuxKeybinding)
	}

	// The resolved command should have no keybinding
	resolved := cfg.GetResolvedPaletteCommands()
	for _, cmd := range resolved {
		if cmd.Name == "showNotifications" {
			if cmd.TmuxKeybinding != "" {
				t.Errorf("expected cleared keybinding (empty string), got '%s'", cmd.TmuxKeybinding)
			}
			// Title should still have the builtin default
			if cmd.Title != "🔔  Notification Center" {
				t.Errorf("expected default title, got '%s'", cmd.Title)
			}
			return
		}
	}
	t.Error("showNotifications not found in resolved commands")
}

func TestPaletteCommands_BuiltinDisable(t *testing.T) {
	tmpDir := t.TempDir()
	writeConfigYAML(t, tmpDir, `
paletteCommands:
  nukeMissions:
    disabled: true
`)

	cfg, _, err := ReadAgencConfig(tmpDir)
	if err != nil {
		t.Fatalf("ReadAgencConfig failed: %v", err)
	}

	resolved := cfg.GetResolvedPaletteCommands()
	for _, cmd := range resolved {
		if cmd.Name == "nukeMissions" {
			t.Error("expected nukeMissions to be disabled (not in resolved list)")
		}
	}
}

func TestPaletteCommands_EmptyOverrideUsesDefaults(t *testing.T) {
	tmpDir := t.TempDir()
	writeConfigYAML(t, tmpDir, `
paletteCommands:
  nukeMissions: {}
`)

	cfg, _, err := ReadAgencConfig(tmpDir)
	if err != nil {
		t.Fatalf("ReadAgencConfig failed: %v", err)
	}

	resolved := cfg.GetResolvedPaletteCommands()
	found := false
	for _, cmd := range resolved {
		if cmd.Name == "nukeMissions" {
			found = true
			if cmd.Title == "" {
				t.Error("expected nukeMissions to have its builtin title")
			}
			break
		}
	}
	if !found {
		t.Error("expected nukeMissions to appear in resolved list (empty override should not disable)")
	}
}

func TestPaletteCommands_CustomWithKeybinding(t *testing.T) {
	tmpDir := t.TempDir()
	writeConfigYAML(t, tmpDir, `
paletteCommands:
  dotfiles:
    title: "📁 Open dotfiles"
    description: "Start a dotfiles mission"
    command: "agenc tmux window new -- agenc mission new mieubrisse/dotfiles"
    tmuxKeybinding: "f"
`)

	cfg, _, err := ReadAgencConfig(tmpDir)
	if err != nil {
		t.Fatalf("ReadAgencConfig failed: %v", err)
	}

	resolved := cfg.GetResolvedPaletteCommands()
	var found bool
	for _, cmd := range resolved {
		if cmd.Name == "dotfiles" {
			found = true
			if cmd.Title != "📁 Open dotfiles" {
				t.Errorf("expected title '📁 Open dotfiles', got '%s'", cmd.Title)
			}
			if cmd.TmuxKeybinding != "f" {
				t.Errorf("expected keybinding 'f', got '%s'", cmd.TmuxKeybinding)
			}
			if cmd.IsBuiltin {
				t.Error("expected dotfiles to not be builtin")
			}
		}
	}
	if !found {
		t.Error("custom command 'dotfiles' not found in resolved list")
	}
}

func TestPaletteCommands_KeybindingUniqueness(t *testing.T) {
	tmpDir := t.TempDir()
	writeConfigYAML(t, tmpDir, `
paletteCommands:
  custom1:
    title: "Custom 1"
    command: "echo test"
    tmuxKeybinding: "-n C-n"
`)

	_, _, err := ReadAgencConfig(tmpDir)
	if err == nil {
		t.Fatal("expected error for duplicate keybinding, got nil")
	}
	if !strings.Contains(err.Error(), "duplicate palette keybinding") {
		t.Errorf("expected error mentioning duplicate keybinding, got: %v", err)
	}
}

func TestPaletteCommands_TitleUniqueness(t *testing.T) {
	tmpDir := t.TempDir()
	writeConfigYAML(t, tmpDir, `
paletteCommands:
  custom1:
    title: "🚀  New Mission"
    command: "echo test"
`)

	_, _, err := ReadAgencConfig(tmpDir)
	if err == nil {
		t.Fatal("expected error for duplicate title, got nil")
	}
	if !strings.Contains(err.Error(), "duplicate palette title") {
		t.Errorf("expected error mentioning duplicate title, got: %v", err)
	}
}

func TestPaletteCommands_RoundTrip(t *testing.T) {
	tmpDir := t.TempDir()
	configDirpath := filepath.Join(tmpDir, ConfigDirname)
	if err := os.MkdirAll(configDirpath, 0755); err != nil {
		t.Fatal(err)
	}

	cfg := &AgencConfig{
		PaletteCommands: map[string]PaletteCommandConfig{
			"dotfiles": {
				Title:          StringPtr("📁 Open dotfiles"),
				Description:    StringPtr("Start a dotfiles mission"),
				Command:        StringPtr("agenc tmux window new -- agenc mission new mieubrisse/dotfiles"),
				TmuxKeybinding: StringPtr("f"),
			},
			"logs": {
				Title:   StringPtr("📋 Server logs"),
				Command: StringPtr("agenc tmux window new -- agenc server logs"),
			},
		},
	}

	if err := WriteAgencConfig(tmpDir, cfg, nil); err != nil {
		t.Fatalf("WriteAgencConfig failed: %v", err)
	}

	got, _, err := ReadAgencConfig(tmpDir)
	if err != nil {
		t.Fatalf("ReadAgencConfig failed: %v", err)
	}

	if len(got.PaletteCommands) != 2 {
		t.Fatalf("expected 2 palette commands, got %d", len(got.PaletteCommands))
	}

	dotfiles, ok := got.PaletteCommands["dotfiles"]
	if !ok {
		t.Fatal("expected 'dotfiles' palette command to exist")
	}
	if derefStr(dotfiles.Title) != "📁 Open dotfiles" {
		t.Errorf("expected title '📁 Open dotfiles', got '%s'", derefStr(dotfiles.Title))
	}
	if derefStr(dotfiles.Command) != "agenc tmux window new -- agenc mission new mieubrisse/dotfiles" {
		t.Errorf("expected command 'agenc tmux window new -- agenc mission new mieubrisse/dotfiles', got '%s'", derefStr(dotfiles.Command))
	}
	if derefStr(dotfiles.TmuxKeybinding) != "f" {
		t.Errorf("expected keybinding 'f', got '%s'", derefStr(dotfiles.TmuxKeybinding))
	}
}

func TestPaletteCommands_CustomMissingTitle(t *testing.T) {
	tmpDir := t.TempDir()
	writeConfigYAML(t, tmpDir, `
paletteCommands:
  custom1:
    command: "echo test"
`)

	_, _, err := ReadAgencConfig(tmpDir)
	if err == nil {
		t.Fatal("expected error for missing title, got nil")
	}
	if !strings.Contains(err.Error(), "title") {
		t.Errorf("expected error mentioning title, got: %v", err)
	}
}

func TestPaletteCommands_CustomMissingCommand(t *testing.T) {
	tmpDir := t.TempDir()
	writeConfigYAML(t, tmpDir, `
paletteCommands:
  custom1:
    title: "My Command"
`)

	_, _, err := ReadAgencConfig(tmpDir)
	if err == nil {
		t.Fatal("expected error for missing command, got nil")
	}
	if !strings.Contains(err.Error(), "command") {
		t.Errorf("expected error mentioning command, got: %v", err)
	}
}

func TestPaletteCommands_InvalidName(t *testing.T) {
	tmpDir := t.TempDir()
	writeConfigYAML(t, tmpDir, `
paletteCommands:
  123bad:
    title: "Bad Name"
    command: "echo test"
`)

	_, _, err := ReadAgencConfig(tmpDir)
	if err == nil {
		t.Fatal("expected error for invalid command name, got nil")
	}
	if !strings.Contains(err.Error(), "invalid") {
		t.Errorf("expected error mentioning invalid name, got: %v", err)
	}
}

func TestPaletteCommands_OrderPreserved(t *testing.T) {
	tmpDir := t.TempDir()
	writeConfigYAML(t, tmpDir, `
paletteCommands:
  zzz:
    title: "ZZZ"
    command: "echo test"
  aaa:
    title: "AAA"
    command: "echo test"
`)

	cfg, _, err := ReadAgencConfig(tmpDir)
	if err != nil {
		t.Fatalf("ReadAgencConfig failed: %v", err)
	}

	resolved := cfg.GetResolvedPaletteCommands()

	// Custom entries should come after all builtins, in alphabetical order
	var customEntries []string
	for _, cmd := range resolved {
		if !cmd.IsBuiltin {
			customEntries = append(customEntries, cmd.Name)
		}
	}

	if len(customEntries) != 2 {
		t.Fatalf("expected 2 custom entries, got %d", len(customEntries))
	}
	if customEntries[0] != "aaa" || customEntries[1] != "zzz" {
		t.Errorf("expected custom entries in alphabetical order [aaa, zzz], got %v", customEntries)
	}
}

func TestIsMissionScoped_True(t *testing.T) {
	cmd := ResolvedPaletteCommand{
		Name:    "stopThisMission",
		Command: "agenc mission stop $AGENC_CALLING_MISSION_UUID",
	}
	if !cmd.IsMissionScoped() {
		t.Error("expected command referencing AGENC_CALLING_MISSION_UUID to be mission-scoped")
	}
}

func TestIsMissionScoped_False(t *testing.T) {
	cmd := ResolvedPaletteCommand{
		Name:    "newMission",
		Command: "agenc mission new",
	}
	if cmd.IsMissionScoped() {
		t.Error("expected command without AGENC_CALLING_MISSION_UUID to not be mission-scoped")
	}
}

func TestGetPaletteTmuxKeybinding_Default(t *testing.T) {
	cfg := &AgencConfig{}
	if got := cfg.GetPaletteTmuxKeybinding(); got != DefaultPaletteTmuxKeybinding {
		t.Errorf("expected default palette keybinding '%s', got '%s'", DefaultPaletteTmuxKeybinding, got)
	}
}

func TestGetPaletteTmuxKeybinding_Custom(t *testing.T) {
	cfg := &AgencConfig{PaletteTmuxKeybinding: "p"}
	if got := cfg.GetPaletteTmuxKeybinding(); got != "p" {
		t.Errorf("expected custom palette keybinding 'p', got '%s'", got)
	}
}

func TestPaletteTmuxKeybinding_RoundTrip(t *testing.T) {
	tmpDir := t.TempDir()
	configDirpath := filepath.Join(tmpDir, ConfigDirname)
	if err := os.MkdirAll(configDirpath, 0755); err != nil {
		t.Fatal(err)
	}

	cfg := &AgencConfig{PaletteTmuxKeybinding: "p"}
	if err := WriteAgencConfig(tmpDir, cfg, nil); err != nil {
		t.Fatalf("WriteAgencConfig failed: %v", err)
	}

	got, _, err := ReadAgencConfig(tmpDir)
	if err != nil {
		t.Fatalf("ReadAgencConfig failed: %v", err)
	}

	if got.PaletteTmuxKeybinding != "p" {
		t.Errorf("expected 'p', got '%s'", got.PaletteTmuxKeybinding)
	}
}

func TestPaletteTmuxKeybinding_ConflictsWithCommand(t *testing.T) {
	tmpDir := t.TempDir()
	// Set palette to "-T agenc x" and a custom command with bare keybinding "x"
	// so the palette key "x" conflicts with the command keybinding "x".
	writeConfigYAML(t, tmpDir, `
paletteTmuxKeybinding: "-T agenc x"
paletteCommands:
  customCmd:
    title: "Custom"
    command: "echo test"
    tmuxKeybinding: "x"
`)

	_, _, err := ReadAgencConfig(tmpDir)
	if err == nil {
		t.Fatal("expected error for palette keybinding conflicting with command keybinding, got nil")
	}
	if !strings.Contains(err.Error(), "palette keybinding") || !strings.Contains(err.Error(), "conflicts") {
		t.Errorf("expected error mentioning palette keybinding conflict, got: %v", err)
	}
}

func TestPaletteCommandConfig_IsEmpty(t *testing.T) {
	empty := PaletteCommandConfig{}
	if !empty.IsEmpty() {
		t.Error("expected empty config to be empty")
	}

	notEmpty := PaletteCommandConfig{Title: StringPtr("test")}
	if notEmpty.IsEmpty() {
		t.Error("expected config with title to not be empty")
	}

	disabled := PaletteCommandConfig{Disabled: true}
	if disabled.IsEmpty() {
		t.Error("expected disabled config to not be empty")
	}
}

// --- Validation tests ---

func TestValidateGitRepoURL(t *testing.T) {
	tests := []struct {
		name    string
		url     string
		wantErr bool
	}{
		{
			name:    "valid HTTPS GitHub URL",
			url:     "https://github.com/owner/repo",
			wantErr: false,
		},
		{
			name:    "valid HTTPS GitHub URL with .git",
			url:     "https://github.com/owner/repo.git",
			wantErr: false,
		},
		{
			name:    "valid SSH GitHub URL",
			url:     "git@github.com:owner/repo",
			wantErr: false,
		},
		{
			name:    "valid SSH GitHub URL with .git",
			url:     "git@github.com:owner/repo.git",
			wantErr: false,
		},
		{
			name:    "empty URL",
			url:     "",
			wantErr: true,
		},
		{
			name:    "invalid HTTPS URL - no path",
			url:     "https://github.com",
			wantErr: true,
		},
		{
			name:    "invalid HTTPS URL - only slash",
			url:     "https://github.com/",
			wantErr: true,
		},
		{
			name:    "invalid HTTPS URL - single component",
			url:     "https://github.com/owner",
			wantErr: true,
		},
		{
			name:    "invalid SSH URL - missing colon",
			url:     "git@github.com/owner/repo",
			wantErr: true,
		},
		{
			name:    "invalid SSH URL - no path",
			url:     "git@github.com:",
			wantErr: true,
		},
		{
			name:    "invalid scheme",
			url:     "ftp://github.com/owner/repo",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateGitRepoURL(tt.url)
			if (err != nil) != tt.wantErr {
				t.Errorf("ValidateGitRepoURL() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestValidatePathNoTraversal(t *testing.T) {
	tests := []struct {
		name    string
		path    string
		wantErr bool
	}{
		{
			name:    "empty path",
			path:    "",
			wantErr: false,
		},
		{
			name:    "valid absolute path",
			path:    "/home/user/project",
			wantErr: false,
		},
		{
			name:    "valid relative path",
			path:    "src/main.go",
			wantErr: false,
		},
		{
			name:    "path with parent traversal",
			path:    "../../../etc/passwd",
			wantErr: true,
		},
		{
			name:    "path with relative in middle",
			path:    "/home/../etc/passwd",
			wantErr: true,
		},
		{
			name:    "path ending with ..",
			path:    "/home/user/..",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidatePathNoTraversal(tt.path)
			if (err != nil) != tt.wantErr {
				t.Errorf("ValidatePathNoTraversal() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestSanitizePrompt(t *testing.T) {
	tests := []struct {
		name         string
		input        string
		wantOutput   string
		wantModified bool
	}{
		{
			name:         "clean string",
			input:        "Hello world!",
			wantOutput:   "Hello world!",
			wantModified: false,
		},
		{
			name:         "string with newlines",
			input:        "Line 1\nLine 2",
			wantOutput:   "Line 1\nLine 2",
			wantModified: false,
		},
		{
			name:         "string with tabs",
			input:        "Column1\tColumn2",
			wantOutput:   "Column1\tColumn2",
			wantModified: false,
		},
		{
			name:         "string with bell character",
			input:        "Alert\a!",
			wantOutput:   "Alert!",
			wantModified: true,
		},
		{
			name:         "string with null character",
			input:        "Test\x00value",
			wantOutput:   "Testvalue",
			wantModified: true,
		},
		{
			name:         "string with ANSI escape",
			input:        "\x1b[31mRed text\x1b[0m",
			wantOutput:   "[31mRed text[0m",
			wantModified: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			output, modified := SanitizePrompt(tt.input)
			if output != tt.wantOutput {
				t.Errorf("SanitizePrompt() output = %q, want %q", output, tt.wantOutput)
			}
			if modified != tt.wantModified {
				t.Errorf("SanitizePrompt() modified = %v, want %v", modified, tt.wantModified)
			}
		})
	}
}

func TestValidateCronSchedule(t *testing.T) {
	tests := []struct {
		name     string
		schedule string
		wantErr  bool
	}{
		{name: "valid - daily at 9am", schedule: "0 9 * * *", wantErr: false},
		{name: "valid - all wildcards", schedule: "* * * * *", wantErr: false},
		{name: "valid - specific weekday", schedule: "0 9 * * 1", wantErr: false},
		{name: "valid - sunday as 0", schedule: "0 0 * * 0", wantErr: false},
		{name: "valid - sunday as 7 (normalized)", schedule: "0 0 * * 7", wantErr: false},
		{name: "valid - specific day and month", schedule: "0 12 15 6 *", wantErr: false},
		{name: "empty schedule", schedule: "", wantErr: true},
		{name: "invalid - step value", schedule: "*/15 * * * *", wantErr: true},
		{name: "invalid - range", schedule: "0 9 * * 1-5", wantErr: true},
		{name: "invalid - list", schedule: "0 9,12 * * *", wantErr: true},
		{name: "invalid - named day", schedule: "0 0 * * SUN", wantErr: true},
		{name: "invalid - named month", schedule: "0 9 1 JAN *", wantErr: true},
		{name: "invalid - too few fields", schedule: "0 9 *", wantErr: true},
		{name: "invalid - too many fields", schedule: "0 0 9 * * * *", wantErr: true},
		{name: "invalid - minute out of range", schedule: "60 9 * * *", wantErr: true},
		{name: "invalid - hour out of range", schedule: "0 24 * * *", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateCronSchedule(tt.schedule)
			if (err != nil) != tt.wantErr {
				t.Errorf("ValidateCronSchedule(%q) error = %v, wantErr %v", tt.schedule, err, tt.wantErr)
			}
		})
	}
}

func TestValidateAndPopulateDefaults(t *testing.T) {
	t.Run("sanitizes cron prompt with control characters", func(t *testing.T) {
		cfg := &AgencConfig{
			Crons: map[string]CronConfig{
				"test": {
					Schedule: "0 9 * * *",
					Prompt:   "Test\x00prompt\awith\x1bcontrols",
				},
			},
		}

		err := ValidateAndPopulateDefaults(cfg)
		if err != nil {
			t.Fatalf("ValidateAndPopulateDefaults() failed: %v", err)
		}

		got := cfg.Crons["test"].Prompt
		want := "Testpromptwithcontrols"
		if got != want {
			t.Errorf("prompt not sanitized: got %q, want %q", got, want)
		}
	})

	t.Run("sanitizes palette command strings", func(t *testing.T) {
		cfg := &AgencConfig{
			PaletteCommands: map[string]PaletteCommandConfig{
				"test": {
					Title:   StringPtr("Test"),
					Command: StringPtr("echo 'test'\x00\x1b"),
				},
			},
		}

		err := ValidateAndPopulateDefaults(cfg)
		if err != nil {
			t.Fatalf("ValidateAndPopulateDefaults() failed: %v", err)
		}

		got := derefStr(cfg.PaletteCommands["test"].Command)
		want := "echo 'test'"
		if got != want {
			t.Errorf("command not sanitized: got %q, want %q", got, want)
		}
	})
}

func TestTrustedMcpServers_UnmarshalYAML_All(t *testing.T) {
	type wrapper struct {
		Trust *TrustedMcpServers `yaml:"trust"`
	}
	input := `trust: all`
	var w wrapper
	if err := yaml.Unmarshal([]byte(input), &w); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if w.Trust == nil {
		t.Fatal("expected non-nil TrustedMcpServers")
	}
	if !w.Trust.All {
		t.Error("expected All=true")
	}
	if len(w.Trust.List) != 0 {
		t.Errorf("expected empty List, got %v", w.Trust.List)
	}
}

func TestTrustedMcpServers_UnmarshalYAML_List(t *testing.T) {
	type wrapper struct {
		Trust *TrustedMcpServers `yaml:"trust"`
	}
	input := "trust:\n  - github\n  - sentry\n"
	var w wrapper
	if err := yaml.Unmarshal([]byte(input), &w); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if w.Trust == nil {
		t.Fatal("expected non-nil TrustedMcpServers")
	}
	if w.Trust.All {
		t.Error("expected All=false")
	}
	if len(w.Trust.List) != 2 || w.Trust.List[0] != "github" || w.Trust.List[1] != "sentry" {
		t.Errorf("expected [github sentry], got %v", w.Trust.List)
	}
}

func TestTrustedMcpServers_UnmarshalYAML_EmptyList(t *testing.T) {
	type wrapper struct {
		Trust *TrustedMcpServers `yaml:"trust"`
	}
	input := "trust: []\n"
	var w wrapper
	if err := yaml.Unmarshal([]byte(input), &w); err == nil {
		t.Fatal("expected error for empty list, got nil")
	}
}

func TestTrustedMcpServers_UnmarshalYAML_InvalidString(t *testing.T) {
	type wrapper struct {
		Trust *TrustedMcpServers `yaml:"trust"`
	}
	input := `trust: none`
	var w wrapper
	if err := yaml.Unmarshal([]byte(input), &w); err == nil {
		t.Fatal("expected error for invalid string, got nil")
	}
}

func TestReadAgencConfig_TrustedMcpServers_All(t *testing.T) {
	tmpDir := t.TempDir()
	configDirpath := filepath.Join(tmpDir, ConfigDirname)
	if err := os.MkdirAll(configDirpath, 0755); err != nil {
		t.Fatal(err)
	}

	content := `repoConfig:
  github.com/owner/repo:
    trustedMcpServers: all
`
	if err := os.WriteFile(filepath.Join(configDirpath, ConfigFilename), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	cfg, _, err := ReadAgencConfig(tmpDir)
	if err != nil {
		t.Fatalf("ReadAgencConfig failed: %v", err)
	}

	rc, ok := cfg.RepoConfigs["github.com/owner/repo"]
	if !ok {
		t.Fatal("repo not found in config")
	}
	if rc.TrustedMcpServers == nil {
		t.Fatal("expected non-nil TrustedMcpServers")
	}
	if !rc.TrustedMcpServers.All {
		t.Error("expected All=true")
	}
}

func TestReadAgencConfig_TrustedMcpServers_List(t *testing.T) {
	tmpDir := t.TempDir()
	configDirpath := filepath.Join(tmpDir, ConfigDirname)
	if err := os.MkdirAll(configDirpath, 0755); err != nil {
		t.Fatal(err)
	}

	content := "repoConfig:\n  github.com/owner/repo:\n    trustedMcpServers:\n      - github\n      - sentry\n"
	if err := os.WriteFile(filepath.Join(configDirpath, ConfigFilename), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	cfg, _, err := ReadAgencConfig(tmpDir)
	if err != nil {
		t.Fatalf("ReadAgencConfig failed: %v", err)
	}

	rc := cfg.RepoConfigs["github.com/owner/repo"]
	if rc.TrustedMcpServers == nil {
		t.Fatal("expected non-nil TrustedMcpServers")
	}
	if rc.TrustedMcpServers.All {
		t.Error("expected All=false")
	}
	if len(rc.TrustedMcpServers.List) != 2 {
		t.Errorf("expected 2 servers, got %d", len(rc.TrustedMcpServers.List))
	}
}

func TestReadAgencConfig_TrustedMcpServers_Invalid(t *testing.T) {
	tmpDir := t.TempDir()
	configDirpath := filepath.Join(tmpDir, ConfigDirname)
	if err := os.MkdirAll(configDirpath, 0755); err != nil {
		t.Fatal(err)
	}

	content := `repoConfig:
  github.com/owner/repo:
    trustedMcpServers: none
`
	if err := os.WriteFile(filepath.Join(configDirpath, ConfigFilename), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	_, _, err := ReadAgencConfig(tmpDir)
	if err == nil {
		t.Fatal("expected error for invalid trustedMcpServers, got nil")
	}
}

func TestTrustedMcpServers_RoundTrip(t *testing.T) {
	tmpDir := t.TempDir()
	configDirpath := filepath.Join(tmpDir, ConfigDirname)
	if err := os.MkdirAll(configDirpath, 0755); err != nil {
		t.Fatal(err)
	}

	allServers := &TrustedMcpServers{All: true}
	listServers := &TrustedMcpServers{List: []string{"github", "sentry"}}

	cfg := &AgencConfig{
		RepoConfigs: map[string]RepoConfig{
			"github.com/owner/repo1": {TrustedMcpServers: allServers},
			"github.com/owner/repo2": {TrustedMcpServers: listServers},
			"github.com/owner/repo3": {},
		},
	}

	if err := WriteAgencConfig(tmpDir, cfg, nil); err != nil {
		t.Fatalf("WriteAgencConfig failed: %v", err)
	}

	got, _, err := ReadAgencConfig(tmpDir)
	if err != nil {
		t.Fatalf("ReadAgencConfig failed: %v", err)
	}

	rc1 := got.RepoConfigs["github.com/owner/repo1"]
	if rc1.TrustedMcpServers == nil || !rc1.TrustedMcpServers.All {
		t.Errorf("repo1: expected TrustedMcpServers.All=true, got %+v", rc1.TrustedMcpServers)
	}

	rc2 := got.RepoConfigs["github.com/owner/repo2"]
	if rc2.TrustedMcpServers == nil || rc2.TrustedMcpServers.All {
		t.Errorf("repo2: expected TrustedMcpServers with list, got %+v", rc2.TrustedMcpServers)
	}
	if len(rc2.TrustedMcpServers.List) != 2 || rc2.TrustedMcpServers.List[0] != "github" {
		t.Errorf("repo2: expected [github sentry], got %v", rc2.TrustedMcpServers.List)
	}

	rc3 := got.RepoConfigs["github.com/owner/repo3"]
	if rc3.TrustedMcpServers != nil {
		t.Errorf("repo3: expected nil TrustedMcpServers, got %+v", rc3.TrustedMcpServers)
	}
}

func TestGetClaudeArgs(t *testing.T) {
	cfg := &AgencConfig{
		ClaudeArgs: []string{"--verbose", "--no-color"},
		RepoConfigs: map[string]RepoConfig{
			"github.com/owner/repo1": {ClaudeArgs: []string{"--model", "opus"}},
			"github.com/owner/repo2": {},
		},
	}

	// Repo with per-repo args gets global + per-repo
	got := cfg.GetClaudeArgs("github.com/owner/repo1")
	expected := []string{"--verbose", "--no-color", "--model", "opus"}
	if len(got) != len(expected) {
		t.Fatalf("repo1: expected %v, got %v", expected, got)
	}
	for i := range expected {
		if got[i] != expected[i] {
			t.Errorf("repo1[%d]: expected %q, got %q", i, expected[i], got[i])
		}
	}

	// Repo without per-repo args gets only global
	got = cfg.GetClaudeArgs("github.com/owner/repo2")
	if len(got) != 2 || got[0] != "--verbose" || got[1] != "--no-color" {
		t.Errorf("repo2: expected [--verbose --no-color], got %v", got)
	}

	// Unknown repo gets only global
	got = cfg.GetClaudeArgs("github.com/owner/unknown")
	if len(got) != 2 || got[0] != "--verbose" || got[1] != "--no-color" {
		t.Errorf("unknown repo: expected [--verbose --no-color], got %v", got)
	}

	// Empty repo name gets only global
	got = cfg.GetClaudeArgs("")
	if len(got) != 2 || got[0] != "--verbose" || got[1] != "--no-color" {
		t.Errorf("empty repo: expected [--verbose --no-color], got %v", got)
	}

	// Empty config returns nil/empty
	cfgEmpty := &AgencConfig{}
	got = cfgEmpty.GetClaudeArgs("github.com/owner/repo1")
	if len(got) != 0 {
		t.Errorf("empty config: expected empty, got %v", got)
	}

	// Only per-repo, no global
	cfgNoGlobal := &AgencConfig{
		RepoConfigs: map[string]RepoConfig{
			"github.com/owner/repo1": {ClaudeArgs: []string{"--debug"}},
		},
	}
	got = cfgNoGlobal.GetClaudeArgs("github.com/owner/repo1")
	if len(got) != 1 || got[0] != "--debug" {
		t.Errorf("no global: expected [--debug], got %v", got)
	}
}

func TestClaudeArgs_RoundTrip(t *testing.T) {
	tmpDir := t.TempDir()
	configDirpath := filepath.Join(tmpDir, ConfigDirname)
	if err := os.MkdirAll(configDirpath, 0755); err != nil {
		t.Fatal(err)
	}

	cfg := &AgencConfig{
		ClaudeArgs: []string{"--verbose"},
		RepoConfigs: map[string]RepoConfig{
			"github.com/owner/repo1": {ClaudeArgs: []string{"--model", "opus"}},
			"github.com/owner/repo2": {},
		},
	}

	if err := WriteAgencConfig(tmpDir, cfg, nil); err != nil {
		t.Fatalf("WriteAgencConfig failed: %v", err)
	}

	got, _, err := ReadAgencConfig(tmpDir)
	if err != nil {
		t.Fatalf("ReadAgencConfig failed: %v", err)
	}

	if len(got.ClaudeArgs) != 1 || got.ClaudeArgs[0] != "--verbose" {
		t.Errorf("expected global claudeArgs [--verbose], got %v", got.ClaudeArgs)
	}

	rc1 := got.RepoConfigs["github.com/owner/repo1"]
	if len(rc1.ClaudeArgs) != 2 || rc1.ClaudeArgs[0] != "--model" || rc1.ClaudeArgs[1] != "opus" {
		t.Errorf("expected repo1 claudeArgs [--model opus], got %v", rc1.ClaudeArgs)
	}

	rc2 := got.RepoConfigs["github.com/owner/repo2"]
	if len(rc2.ClaudeArgs) != 0 {
		t.Errorf("expected empty claudeArgs for repo2, got %v", rc2.ClaudeArgs)
	}
}

func TestPostUpdateHook_RoundTrip(t *testing.T) {
	tmpDir := t.TempDir()
	configDirpath := filepath.Join(tmpDir, ConfigDirname)
	if err := os.MkdirAll(configDirpath, 0755); err != nil {
		t.Fatal(err)
	}

	cfg := &AgencConfig{
		RepoConfigs: map[string]RepoConfig{
			"github.com/owner/repo1": {PostUpdateHook: "make setup"},
			"github.com/owner/repo2": {},
		},
	}

	if err := WriteAgencConfig(tmpDir, cfg, nil); err != nil {
		t.Fatalf("WriteAgencConfig failed: %v", err)
	}

	got, _, err := ReadAgencConfig(tmpDir)
	if err != nil {
		t.Fatalf("ReadAgencConfig failed: %v", err)
	}

	rc1 := got.RepoConfigs["github.com/owner/repo1"]
	if rc1.PostUpdateHook != "make setup" {
		t.Errorf("expected repo1 postUpdateHook 'make setup', got '%s'", rc1.PostUpdateHook)
	}

	rc2 := got.RepoConfigs["github.com/owner/repo2"]
	if rc2.PostUpdateHook != "" {
		t.Errorf("expected empty postUpdateHook for repo2, got '%s'", rc2.PostUpdateHook)
	}
}

func TestPostUpdateHook_FromYAML(t *testing.T) {
	tmpDir := t.TempDir()
	configDirpath := filepath.Join(tmpDir, ConfigDirname)
	if err := os.MkdirAll(configDirpath, 0755); err != nil {
		t.Fatal(err)
	}

	yamlContent := `
repoConfig:
  github.com/owner/repo:
    alwaysSynced: true
    postUpdateHook: "npm install && npm run build"
`
	configFilepath := filepath.Join(configDirpath, ConfigFilename)
	if err := os.WriteFile(configFilepath, []byte(yamlContent), 0644); err != nil {
		t.Fatal(err)
	}

	cfg, _, err := ReadAgencConfig(tmpDir)
	if err != nil {
		t.Fatalf("ReadAgencConfig failed: %v", err)
	}

	rc := cfg.RepoConfigs["github.com/owner/repo"]
	if !rc.AlwaysSynced {
		t.Error("expected alwaysSynced=true")
	}
	if rc.PostUpdateHook != "npm install && npm run build" {
		t.Errorf("expected postUpdateHook 'npm install && npm run build', got '%s'", rc.PostUpdateHook)
	}
}

// A leftover defaultModel must fail loading loudly, naming the replacement,
// rather than being dropped by the decoder: dropped, every mission that names no
// model would quietly fall back to Claude's own default.
func TestRetiredDefaultModelKeysAreRejectedWithTheReplacement(t *testing.T) {
	tmpDir := t.TempDir()
	writeConfigYAML(t, tmpDir, `
defaultModel: haiku
repoConfig:
  github.com/owner/repo1:
    defaultModel: opus
  github.com/owner/repo2:
    alwaysSynced: true
`)

	_, _, err := ReadAgencConfig(tmpDir)
	if err == nil {
		t.Fatal("expected a config that still sets defaultModel to fail loading")
	}
	for _, expected := range []string{
		"top-level 'defaultModel: haiku'",
		"repoConfig 'github.com/owner/repo1' 'defaultModel: opus'",
		"claudeArgs",
		"--model",
	} {
		if !strings.Contains(err.Error(), expected) {
			t.Errorf("expected the error to mention %q, got: %v", expected, err)
		}
	}
	if strings.Contains(err.Error(), "repo2") {
		t.Errorf("expected repo2, which sets no defaultModel, to go unmentioned, got: %v", err)
	}
}

// The replacement the error asks for must itself load, and carry the model to
// a mission through the claudeArgs chain.
func TestDefaultModelAsClaudeArgsLoads(t *testing.T) {
	tmpDir := t.TempDir()
	writeConfigYAML(t, tmpDir, `
claudeArgs:
  - --model
  - haiku
repoConfig:
  github.com/owner/repo1:
    claudeArgs:
      - --model
      - opus
`)

	cfg, _, err := ReadAgencConfig(tmpDir)
	if err != nil {
		t.Fatalf("ReadAgencConfig failed: %v", err)
	}
	expected := []string{"--model", "haiku", "--model", "opus"}
	if got := cfg.GetClaudeArgs("github.com/owner/repo1"); !reflect.DeepEqual(got, expected) {
		t.Errorf("expected %v, got %v", expected, got)
	}
}

func TestWriteableCopy_GetAccessor(t *testing.T) {
	cfg := &AgencConfig{
		RepoConfigs: map[string]RepoConfig{
			"github.com/o/withCopy":    {WriteableCopy: "/tmp/foo"},
			"github.com/o/withoutCopy": {},
		},
	}
	if got, ok := cfg.GetWriteableCopy("github.com/o/withCopy"); !ok || got != "/tmp/foo" {
		t.Errorf("expected /tmp/foo, got %q ok=%v", got, ok)
	}
	if _, ok := cfg.GetWriteableCopy("github.com/o/withoutCopy"); ok {
		t.Error("expected no writeable copy for repo without one")
	}
	if _, ok := cfg.GetWriteableCopy("github.com/o/notconfigured"); ok {
		t.Error("expected no writeable copy for non-configured repo")
	}
}

func TestWriteableCopy_GetAllWriteableCopies(t *testing.T) {
	cfg := &AgencConfig{
		RepoConfigs: map[string]RepoConfig{
			"github.com/o/a": {WriteableCopy: "/tmp/a"},
			"github.com/o/b": {WriteableCopy: "/tmp/b"},
			"github.com/o/c": {},
		},
	}
	all := cfg.GetAllWriteableCopies()
	if len(all) != 2 {
		t.Errorf("expected 2 writeable copies, got %d", len(all))
	}
	if all["github.com/o/a"] != "/tmp/a" {
		t.Errorf("expected /tmp/a for repo a, got %q", all["github.com/o/a"])
	}
	if all["github.com/o/b"] != "/tmp/b" {
		t.Errorf("expected /tmp/b for repo b, got %q", all["github.com/o/b"])
	}
}

func TestWriteableCopy_NormalizeImpliesAlwaysSynced(t *testing.T) {
	cfg := &AgencConfig{
		RepoConfigs: map[string]RepoConfig{
			"github.com/o/r": {WriteableCopy: "/tmp/foo", AlwaysSynced: false},
			"github.com/o/q": {WriteableCopy: "/tmp/bar", AlwaysSynced: true},
			"github.com/o/s": {AlwaysSynced: false},
		},
	}
	cfg.NormalizeRepoConfigs()

	if !cfg.RepoConfigs["github.com/o/r"].AlwaysSynced {
		t.Error("expected r AlwaysSynced coerced to true (writeable copy set)")
	}
	if !cfg.RepoConfigs["github.com/o/q"].AlwaysSynced {
		t.Error("expected q AlwaysSynced still true")
	}
	if cfg.RepoConfigs["github.com/o/s"].AlwaysSynced {
		t.Error("expected s AlwaysSynced unchanged (no writeable copy)")
	}
}

func TestWriteableCopy_NormalizeAtRead(t *testing.T) {
	tmpDir := t.TempDir()
	writeConfigYAML(t, tmpDir, "repoConfig:\n  github.com/o/r:\n    writeableCopy: /tmp/foo\n    alwaysSynced: false\n")

	cfg, _, err := ReadAgencConfig(tmpDir)
	if err != nil {
		t.Fatalf("ReadAgencConfig failed: %v", err)
	}
	rc, ok := cfg.GetRepoConfig("github.com/o/r")
	if !ok {
		t.Fatal("expected repo config to exist")
	}
	if !rc.AlwaysSynced {
		t.Error("expected AlwaysSynced coerced to true at config read time")
	}
}

func TestSessionTitleMaxWords_DefaultWhenMissing(t *testing.T) {
	tmpDir := t.TempDir()
	configDirpath := filepath.Join(tmpDir, ConfigDirname)
	if err := os.MkdirAll(configDirpath, 0755); err != nil {
		t.Fatal(err)
	}

	cfg := &AgencConfig{}
	if err := WriteAgencConfig(tmpDir, cfg, nil); err != nil {
		t.Fatalf("WriteAgencConfig failed: %v", err)
	}

	got, _, err := ReadAgencConfig(tmpDir)
	if err != nil {
		t.Fatalf("ReadAgencConfig failed: %v", err)
	}

	if v := got.GetSessionTitleMaxWords(); v != DefaultSessionTitleMaxWords {
		t.Errorf("expected default %d, got %d", DefaultSessionTitleMaxWords, v)
	}
}

func TestSessionTitleMaxWords_AcceptsBoundaries(t *testing.T) {
	for _, v := range []int{3, 15, 50} {
		t.Run(fmt.Sprintf("value=%d", v), func(t *testing.T) {
			tmpDir := t.TempDir()
			configDirpath := filepath.Join(tmpDir, ConfigDirname)
			if err := os.MkdirAll(configDirpath, 0755); err != nil {
				t.Fatal(err)
			}

			cfg := &AgencConfig{SessionTitleMaxWords: v}
			if err := WriteAgencConfig(tmpDir, cfg, nil); err != nil {
				t.Fatalf("WriteAgencConfig failed: %v", err)
			}

			got, _, err := ReadAgencConfig(tmpDir)
			if err != nil {
				t.Fatalf("ReadAgencConfig failed for value %d: %v", v, err)
			}
			if got.SessionTitleMaxWords != v {
				t.Errorf("expected %d, got %d", v, got.SessionTitleMaxWords)
			}
		})
	}
}

func TestSessionTitleMaxWords_RejectsOutOfRange(t *testing.T) {
	for _, v := range []int{-1, 1, 2, 51, 1000} {
		t.Run(fmt.Sprintf("value=%d", v), func(t *testing.T) {
			tmpDir := t.TempDir()
			configDirpath := filepath.Join(tmpDir, ConfigDirname)
			if err := os.MkdirAll(configDirpath, 0755); err != nil {
				t.Fatal(err)
			}

			cfg := &AgencConfig{SessionTitleMaxWords: v}
			if err := WriteAgencConfig(tmpDir, cfg, nil); err != nil {
				t.Fatalf("WriteAgencConfig failed: %v", err)
			}

			_, _, err := ReadAgencConfig(tmpDir)
			if err == nil {
				t.Errorf("expected ReadAgencConfig to reject %d, got nil error", v)
			}
		})
	}
}

// TestValidateSessionTitleMaxWords exercises the validator directly. Zero is
// rejected here even though the file-load path tolerates zero (because zero
// after YAML unmarshal is indistinguishable from a missing key). The CLI
// `config set` path calls this validator on user input and must reject zero.
func TestValidateSessionTitleMaxWords(t *testing.T) {
	tests := []struct {
		v       int
		wantErr bool
	}{
		{v: -1, wantErr: true},
		{v: 0, wantErr: true},
		{v: 1, wantErr: true},
		{v: 2, wantErr: true},
		{v: 3, wantErr: false},
		{v: 15, wantErr: false},
		{v: 50, wantErr: false},
		{v: 51, wantErr: true},
		{v: 1000, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("v=%d", tt.v), func(t *testing.T) {
			err := ValidateSessionTitleMaxWords(tt.v)
			if tt.wantErr && err == nil {
				t.Errorf("expected error for v=%d, got nil", tt.v)
			}
			if !tt.wantErr && err != nil {
				t.Errorf("expected no error for v=%d, got %v", tt.v, err)
			}
		})
	}
}

// joinDiscord was a builtin until the fork removed `agenc discord`. A config.yml
// written before then may still override it, for example with only a keybinding.
// Read as a custom entry that override has no title or command and would stop the
// config loading, and with it every mission, so a retired name is ignored instead.
func TestPaletteCommands_RetiredBuiltinOverrideIsIgnored(t *testing.T) {
	tmpDir := t.TempDir()
	writeConfigYAML(t, tmpDir, `
paletteCommands:
  joinDiscord:
    tmuxKeybinding: "-n C-g"
`)

	cfg, _, err := ReadAgencConfig(tmpDir)
	if err != nil {
		t.Fatalf("a config overriding the retired joinDiscord builtin must still load, got: %v", err)
	}
	for _, cmd := range cfg.GetResolvedPaletteCommands() {
		if cmd.Name == "joinDiscord" || strings.Contains(cmd.Command, "agenc discord") {
			t.Errorf("retired joinDiscord must not reach the palette, got %+v", cmd)
		}
	}
}

// paletteTextNamesTmux reports whether a palette title or description names
// tmux. Builtin palette text is shown under every terminal backend (tmux and
// Rex), so it must not name one backend.
func paletteTextNamesTmux(s *string) bool {
	return s != nil && strings.Contains(strings.ToLower(*s), "tmux")
}

func TestBuiltinPaletteTextNamesNoTerminalBackend(t *testing.T) {
	// Positive control: the check must catch the wording that issue #39 reported.
	if !paletteTextNamesTmux(StringPtr("Attach a mission to this tmux session (auto-resumes stopped/archived missions)")) {
		t.Fatal("control: check failed to flag tmux wording; the test below would prove nothing")
	}
	if paletteTextNamesTmux(nil) {
		t.Fatal("control: a nil text field must not be reported")
	}

	for name, cmd := range BuiltinPaletteCommands {
		if paletteTextNamesTmux(cmd.Title) {
			t.Errorf("builtin %q title names tmux: %q", name, *cmd.Title)
		}
		if paletteTextNamesTmux(cmd.Description) {
			t.Errorf("builtin %q description names tmux: %q", name, *cmd.Description)
		}
	}
}

func TestValidateCronRepo(t *testing.T) {
	for _, ok := range []string{"", "github.com/owner/repo", "github.com/o/.github"} {
		if err := ValidateCronRepo(ok); err != nil {
			t.Errorf("ValidateCronRepo(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{"-x", "../evil", "owner/repo", "https://github.com/o/r", "github.com/-x/y", "github.com/o/-y", "github.com/../y", "github.com/o/r/extra"} {
		if err := ValidateCronRepo(bad); err == nil {
			t.Errorf("ValidateCronRepo(%q) = nil, want error", bad)
		}
	}
}
