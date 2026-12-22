package server

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/launchd"
)

func TestNewCronSyncer(t *testing.T) {
	tempDir := t.TempDir()
	syncer := NewCronSyncer(tempDir)

	if syncer == nil {
		t.Fatal("NewCronSyncer returned nil")
	}
	if syncer.agencDirpath != tempDir {
		t.Errorf("agencDirpath = %v, want %v", syncer.agencDirpath, tempDir)
	}
	if syncer.manager == nil {
		t.Error("manager not initialized")
	}
}

func TestSyncCronsToLaunchd_EmptyCrons(t *testing.T) {
	tempDir := t.TempDir()
	syncer := NewCronSyncer(tempDir)

	crons := make(map[string]config.CronConfig)
	testLog := &syncerTestLogger{}
	err := syncer.SyncCronsToLaunchd(crons, testLog)

	if err != nil {
		t.Errorf("SyncCronsToLaunchd() with empty crons failed: %v", err)
	}
}

// mockLaunchdManager records calls for verification.
type mockLaunchdManager struct {
	loadedLabels    map[string]bool
	loadCalls       []string
	unloadCalls     []string
	removeCalls     []string
	removeJobCalls  []string
	loadedJobLabels []string // returned by ListAgencCronJobs

	// Configurable errors for testing failure paths
	unloadErr    error
	removeJobErr error

	// pollsUntilRemoved is how many IsLoaded calls still see a job after
	// RemoveJobByLabel, the way launchd keeps a job while its process exits.
	pollsUntilRemoved int
	// isLoadedErrsAfterRemove is how many of those calls fail outright first.
	isLoadedErrsAfterRemove int
	// loadedWhileStillPresent records a LoadPlist made before the removed job
	// was gone, which launchd refuses.
	loadedWhileStillPresent bool
}

func newMockManager() *mockLaunchdManager {
	return &mockLaunchdManager{
		loadedLabels: make(map[string]bool),
	}
}

func (m *mockLaunchdManager) IsLoaded(label string) (bool, error) {
	if len(m.removeJobCalls) > 0 && m.removeJobErr == nil {
		if m.isLoadedErrsAfterRemove > 0 {
			m.isLoadedErrsAfterRemove--
			return false, errors.New("simulated launchctl list failure")
		}
		if m.pollsUntilRemoved > 0 {
			m.pollsUntilRemoved--
		} else {
			m.loadedLabels[label] = false
		}
	}
	return m.loadedLabels[label], nil
}

func (m *mockLaunchdManager) LoadPlist(plistPath string) error {
	if len(m.removeJobCalls) > 0 && m.loadedLabels[m.removeJobCalls[0]] {
		m.loadedWhileStillPresent = true
	}
	m.loadCalls = append(m.loadCalls, plistPath)
	return nil
}

func (m *mockLaunchdManager) UnloadPlist(plistPath string) error {
	m.unloadCalls = append(m.unloadCalls, plistPath)
	return m.unloadErr
}

func (m *mockLaunchdManager) RemovePlist(plistPath string) error {
	m.removeCalls = append(m.removeCalls, plistPath)
	return nil
}

func (m *mockLaunchdManager) ListAgencCronJobs(_ string) ([]string, error) {
	return m.loadedJobLabels, nil
}

func (m *mockLaunchdManager) RemoveJobByLabel(label string) error {
	m.removeJobCalls = append(m.removeJobCalls, label)
	return m.removeJobErr
}

func TestSyncCronJob_UnchangedContentSkipsReload(t *testing.T) {
	agencDir := t.TempDir()
	plistDir := t.TempDir()

	mock := newMockManager()
	syncer := newCronSyncerWithManager(agencDir, mock)

	cronCfg := config.CronConfig{
		ID:       "test-uuid-1234",
		Schedule: "0 9 * * *",
		Prompt:   "do stuff",
		Repo:     "github.com/owner/repo",
	}

	testLog := &syncerTestLogger{}

	// First sync: should write plist and call LoadPlist
	err := syncer.syncCronJob("test-job", cronCfg, plistDir, "/usr/bin/agenc", testLog)
	if err != nil {
		t.Fatalf("first sync failed: %v", err)
	}
	if len(mock.loadCalls) != 1 {
		t.Fatalf("expected 1 load call after first sync, got %d", len(mock.loadCalls))
	}

	// Mark as loaded for second sync, reset call tracking
	mock.loadCalls = nil
	mock.loadedLabels[launchd.CronToLabel(syncer.cronPlistPrefix, "test-uuid-1234")] = true

	// Second sync with same config: should NOT call load or unload
	err = syncer.syncCronJob("test-job", cronCfg, plistDir, "/usr/bin/agenc", testLog)
	if err != nil {
		t.Fatalf("second sync failed: %v", err)
	}
	if len(mock.loadCalls) != 0 {
		t.Errorf("expected 0 load calls on unchanged sync, got %d", len(mock.loadCalls))
	}
	if len(mock.unloadCalls) != 0 {
		t.Errorf("expected 0 unload calls on unchanged sync, got %d", len(mock.unloadCalls))
	}
}

func TestSyncCronJob_ContentChangeTriggersReload(t *testing.T) {
	agencDir := t.TempDir()
	plistDir := t.TempDir()

	mock := newMockManager()
	syncer := newCronSyncerWithManager(agencDir, mock)

	cronCfg := config.CronConfig{
		ID:       "test-uuid-1234",
		Schedule: "0 9 * * *",
		Prompt:   "original prompt",
		Repo:     "github.com/owner/repo",
	}

	testLog := &syncerTestLogger{}

	// First sync
	err := syncer.syncCronJob("test-job", cronCfg, plistDir, "/usr/bin/agenc", testLog)
	if err != nil {
		t.Fatalf("first sync failed: %v", err)
	}

	// Mark as loaded, reset call tracking
	mock.loadedLabels[launchd.CronToLabel(syncer.cronPlistPrefix, "test-uuid-1234")] = true
	mock.loadCalls = nil
	mock.unloadCalls = nil

	// Change the prompt
	cronCfg.Prompt = "updated prompt"

	// Second sync: should unload + load (reload)
	err = syncer.syncCronJob("test-job", cronCfg, plistDir, "/usr/bin/agenc", testLog)
	if err != nil {
		t.Fatalf("second sync failed: %v", err)
	}
	if len(mock.unloadCalls) != 1 {
		t.Errorf("expected 1 unload call on content change, got %d", len(mock.unloadCalls))
	}
	if len(mock.loadCalls) != 1 {
		t.Errorf("expected 1 load call on content change, got %d", len(mock.loadCalls))
	}
}

func TestSyncCronJob_UnloadFailsFallsBackToRemoveJobByLabel(t *testing.T) {
	agencDir := t.TempDir()
	plistDir := t.TempDir()

	mock := newMockManager()
	syncer := newCronSyncerWithManager(agencDir, mock)

	cronCfg := config.CronConfig{
		ID:       "test-uuid-1234",
		Schedule: "0 9 * * *",
		Prompt:   "original prompt",
		Repo:     "github.com/owner/repo",
	}

	testLog := &syncerTestLogger{}

	// First sync to write plist and load
	err := syncer.syncCronJob("test-job", cronCfg, plistDir, "/usr/bin/agenc", testLog)
	if err != nil {
		t.Fatalf("first sync failed: %v", err)
	}

	// Mark as loaded, configure unload to fail, reset tracking
	mock.loadedLabels[launchd.CronToLabel(syncer.cronPlistPrefix, "test-uuid-1234")] = true
	mock.unloadErr = errors.New("simulated unload failure")
	mock.loadCalls = nil
	mock.unloadCalls = nil
	mock.removeJobCalls = nil

	// Change prompt to trigger reload
	cronCfg.Prompt = "updated prompt"

	// Sync should succeed via RemoveJobByLabel fallback
	err = syncer.syncCronJob("test-job", cronCfg, plistDir, "/usr/bin/agenc", testLog)
	if err != nil {
		t.Fatalf("sync with unload failure should succeed via fallback: %v", err)
	}
	if len(mock.unloadCalls) != 1 {
		t.Errorf("expected 1 unload attempt, got %d", len(mock.unloadCalls))
	}
	if len(mock.removeJobCalls) != 1 {
		t.Errorf("expected 1 RemoveJobByLabel fallback call, got %d", len(mock.removeJobCalls))
	}
	if len(mock.loadCalls) != 1 {
		t.Errorf("expected 1 load call after fallback, got %d", len(mock.loadCalls))
	}
}

func TestSyncCronJob_UnloadAndRemoveBothFail(t *testing.T) {
	agencDir := t.TempDir()
	plistDir := t.TempDir()

	mock := newMockManager()
	syncer := newCronSyncerWithManager(agencDir, mock)

	cronCfg := config.CronConfig{
		ID:       "test-uuid-1234",
		Schedule: "0 9 * * *",
		Prompt:   "original prompt",
		Repo:     "github.com/owner/repo",
	}

	testLog := &syncerTestLogger{}

	// First sync
	err := syncer.syncCronJob("test-job", cronCfg, plistDir, "/usr/bin/agenc", testLog)
	if err != nil {
		t.Fatalf("first sync failed: %v", err)
	}

	// Mark as loaded, configure both unload and remove to fail
	mock.loadedLabels[launchd.CronToLabel(syncer.cronPlistPrefix, "test-uuid-1234")] = true
	mock.unloadErr = errors.New("unload failed")
	mock.removeJobErr = errors.New("remove failed")
	mock.loadCalls = nil

	// Change prompt to trigger reload
	cronCfg.Prompt = "updated prompt"

	// Sync should fail — both unload paths exhausted
	err = syncer.syncCronJob("test-job", cronCfg, plistDir, "/usr/bin/agenc", testLog)
	if err == nil {
		t.Fatal("expected error when both unload and remove fail")
	}
	// LoadPlist should NOT have been called
	if len(mock.loadCalls) != 0 {
		t.Errorf("expected 0 load calls when removal fails, got %d", len(mock.loadCalls))
	}
}

// syncChangedCronThroughRemoveFallback syncs a loaded cron whose prompt changed
// while UnloadPlist fails, so the reload goes through RemoveJobByLabel.
func syncChangedCronThroughRemoveFallback(t *testing.T, mock *mockLaunchdManager, removalTimeout time.Duration) error {
	t.Helper()

	syncer := newCronSyncerWithManager(t.TempDir(), mock)
	syncer.removalPollInterval = time.Millisecond
	syncer.removalTimeout = removalTimeout
	plistDir := t.TempDir()
	testLog := &syncerTestLogger{}

	cronCfg := config.CronConfig{
		ID:       "test-uuid-1234",
		Schedule: "0 9 * * *",
		Prompt:   "original prompt",
	}
	if err := syncer.syncCronJob("test-job", cronCfg, plistDir, "/usr/bin/agenc", testLog); err != nil {
		t.Fatalf("first sync failed: %v", err)
	}

	mock.loadedLabels[launchd.CronToLabel(syncer.cronPlistPrefix, cronCfg.ID)] = true
	mock.unloadErr = errors.New("simulated unload failure")
	mock.loadCalls = nil

	cronCfg.Prompt = "updated prompt"
	return syncer.syncCronJob("test-job", cronCfg, plistDir, "/usr/bin/agenc", testLog)
}

func TestSyncCronJob_RemoveFallbackWaitsForJobToGo(t *testing.T) {
	mock := newMockManager()
	mock.pollsUntilRemoved = 3
	mock.isLoadedErrsAfterRemove = 1 // one failed check must not end the wait

	if err := syncChangedCronThroughRemoveFallback(t, mock, 10*time.Second); err != nil {
		t.Fatalf("sync should succeed once the job is gone: %v", err)
	}
	if mock.loadedWhileStillPresent {
		t.Error("LoadPlist was called while the removed job was still in launchd")
	}
	if len(mock.loadCalls) != 1 {
		t.Errorf("expected 1 load call once the job is gone, got %d", len(mock.loadCalls))
	}
}

func TestSyncCronJob_RemoveFallbackDoesNotLoadWhenJobNeverGoes(t *testing.T) {
	mock := newMockManager()
	mock.pollsUntilRemoved = 1_000_000

	err := syncChangedCronThroughRemoveFallback(t, mock, 20*time.Millisecond)
	if err == nil {
		t.Fatal("expected an error when the removed job never goes")
	}
	if len(mock.loadCalls) != 0 {
		t.Errorf("expected 0 load calls while the job is still in launchd, got %d", len(mock.loadCalls))
	}
}

func TestSyncCronJob_NewCronWritesAndLoads(t *testing.T) {
	agencDir := t.TempDir()
	plistDir := t.TempDir()

	mock := newMockManager()
	syncer := newCronSyncerWithManager(agencDir, mock)

	cronCfg := config.CronConfig{
		ID:       "new-uuid-5678",
		Schedule: "0 12 * * *",
		Prompt:   "new job prompt",
	}

	testLog := &syncerTestLogger{}

	err := syncer.syncCronJob("new-job", cronCfg, plistDir, "/usr/bin/agenc", testLog)
	if err != nil {
		t.Fatalf("sync failed: %v", err)
	}

	// Should have written the plist file
	plistPath := filepath.Join(plistDir, launchd.CronToPlistFilename(syncer.cronPlistPrefix, "new-uuid-5678"))
	if _, err := os.Stat(plistPath); os.IsNotExist(err) {
		t.Error("expected plist file to be written")
	}

	// Should have called LoadPlist
	if len(mock.loadCalls) != 1 {
		t.Errorf("expected 1 load call, got %d", len(mock.loadCalls))
	}
}

func TestSyncCronJob_DisabledCronUnloads(t *testing.T) {
	agencDir := t.TempDir()
	plistDir := t.TempDir()

	mock := newMockManager()
	syncer := newCronSyncerWithManager(agencDir, mock)

	enabled := false
	cronCfg := config.CronConfig{
		ID:       "disabled-uuid",
		Schedule: "0 9 * * *",
		Prompt:   "disabled job",
		Enabled:  &enabled,
	}

	testLog := &syncerTestLogger{}

	// First sync with enabled to create the plist
	enabledCfg := cronCfg
	enabledVal := true
	enabledCfg.Enabled = &enabledVal
	err := syncer.syncCronJob("test-job", enabledCfg, plistDir, "/usr/bin/agenc", testLog)
	if err != nil {
		t.Fatalf("initial sync failed: %v", err)
	}

	// Mark as loaded, reset tracking
	mock.loadedLabels[launchd.CronToLabel(syncer.cronPlistPrefix, "disabled-uuid")] = true
	mock.loadCalls = nil
	mock.unloadCalls = nil

	// Sync with disabled config: should unload
	err = syncer.syncCronJob("test-job", cronCfg, plistDir, "/usr/bin/agenc", testLog)
	if err != nil {
		t.Fatalf("disabled sync failed: %v", err)
	}
	if len(mock.unloadCalls) != 1 {
		t.Errorf("expected 1 unload call for disabled cron, got %d", len(mock.unloadCalls))
	}
	if len(mock.loadCalls) != 0 {
		t.Errorf("expected 0 load calls for disabled cron, got %d", len(mock.loadCalls))
	}
}

func TestSyncCronJob_DisabledNotLoadedIsNoop(t *testing.T) {
	agencDir := t.TempDir()
	plistDir := t.TempDir()

	mock := newMockManager()
	syncer := newCronSyncerWithManager(agencDir, mock)

	enabled := false
	cronCfg := config.CronConfig{
		ID:       "disabled-uuid",
		Schedule: "0 9 * * *",
		Prompt:   "disabled job",
		Enabled:  &enabled,
	}

	testLog := &syncerTestLogger{}

	// Sync disabled cron that's not loaded: should not call unload or load
	err := syncer.syncCronJob("test-job", cronCfg, plistDir, "/usr/bin/agenc", testLog)
	if err != nil {
		t.Fatalf("sync failed: %v", err)
	}
	if len(mock.unloadCalls) != 0 {
		t.Errorf("expected 0 unload calls, got %d", len(mock.unloadCalls))
	}
	if len(mock.loadCalls) != 0 {
		t.Errorf("expected 0 load calls, got %d", len(mock.loadCalls))
	}
}

func TestRemoveOrphanedLaunchdJobs(t *testing.T) {
	agencDir := t.TempDir()

	mock := newMockManager()
	syncer := newCronSyncerWithManager(agencDir, mock)

	// Simulate launchd having jobs for known UUID, unknown UUID, and legacy label
	mock.loadedJobLabels = []string{
		launchd.CronToLabel(syncer.cronPlistPrefix, "known-uuid"),
		launchd.CronToLabel(syncer.cronPlistPrefix, "orphan-uuid"),
		"agenc-cron-legacy-name",
	}

	crons := map[string]config.CronConfig{
		"my-cron": {ID: "known-uuid", Schedule: "0 9 * * *", Prompt: "test"},
	}

	testLog := &syncerTestLogger{}
	err := syncer.removeOrphanedLaunchdJobs(crons, testLog)
	if err != nil {
		t.Fatalf("removeOrphanedLaunchdJobs failed: %v", err)
	}

	// Should have removed the orphan UUID and legacy label, but NOT the known one
	if len(mock.removeJobCalls) != 2 {
		t.Fatalf("expected 2 removeJobByLabel calls, got %d: %v", len(mock.removeJobCalls), mock.removeJobCalls)
	}

	removed := make(map[string]bool)
	for _, label := range mock.removeJobCalls {
		removed[label] = true
	}

	if !removed[launchd.CronToLabel(syncer.cronPlistPrefix, "orphan-uuid")] {
		t.Error("expected orphan-uuid to be removed")
	}
	if !removed["agenc-cron-legacy-name"] {
		t.Error("expected legacy label to be removed")
	}
	if removed[launchd.CronToLabel(syncer.cronPlistPrefix, "known-uuid")] {
		t.Error("known-uuid should NOT have been removed")
	}
}

// syncerTestLogger is a minimal logger for testing cron syncer.
type syncerTestLogger struct{}

func (l *syncerTestLogger) Printf(format string, v ...any) {}

// TestBuildCronPlistXML_DefaultNamespaceIncludesHomeUserPath verifies that the
// generated plist always populates HOME, USER, and PATH in EnvironmentVariables,
// even for the default-namespace installation. launchd starts processes with a
// minimal environment, so without these set the agenc binary fails with
// EX_CONFIG (78) when trying to resolve ~/.agenc/.
func TestBuildCronPlistXML_DefaultNamespaceIncludesHomeUserPath(t *testing.T) {
	// Use the default agenc dirpath (no namespace suffix) to exercise the path
	// that previously left envVars nil.
	t.Setenv("AGENC_DIRPATH", "")
	t.Setenv("HOME", "/Users/testuser")
	t.Setenv("USER", "testuser")

	defaultDirpath, err := config.GetAgencDirpath()
	if err != nil {
		t.Fatalf("GetAgencDirpath failed: %v", err)
	}
	if config.GetNamespaceSuffix(defaultDirpath) != "" {
		t.Fatalf("test precondition: expected empty namespace suffix for default dirpath, got %q", config.GetNamespaceSuffix(defaultDirpath))
	}

	mock := newMockManager()
	syncer := newCronSyncerWithManager(defaultDirpath, mock)

	cronCfg := config.CronConfig{
		ID:       "test-uuid-env",
		Schedule: "0 9 * * *",
		Prompt:   "test",
	}

	xmlData, err := syncer.buildCronPlistXML("test-job", cronCfg, "agenc-cron.test-uuid-env", "/usr/bin/agenc")
	if err != nil {
		t.Fatalf("buildCronPlistXML failed: %v", err)
	}
	if xmlData == nil {
		t.Fatal("expected XML data, got nil")
	}

	xmlStr := string(xmlData)
	if !strings.Contains(xmlStr, "<key>EnvironmentVariables</key>") {
		t.Errorf("expected EnvironmentVariables block in plist XML, got:\n%s", xmlStr)
	}
	for _, requiredKey := range []string{"HOME", "USER", "PATH"} {
		if !strings.Contains(xmlStr, "<key>"+requiredKey+"</key>") {
			t.Errorf("expected %s in EnvironmentVariables, got:\n%s", requiredKey, xmlStr)
		}
	}
	if !strings.Contains(xmlStr, "<string>/Users/testuser</string>") {
		t.Errorf("expected HOME value '/Users/testuser' in plist XML, got:\n%s", xmlStr)
	}
	if !strings.Contains(xmlStr, "<string>"+fallbackCronPATH+"</string>") {
		t.Errorf("expected the fallback PATH %q when no plist PATH is set, got:\n%s", fallbackCronPATH, xmlStr)
	}
	if fallbackCronPATH != "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin" {
		t.Errorf("fallback PATH changed: %q", fallbackCronPATH)
	}
}

// TestBuildCronPlistXML_UsesPlistPATH verifies that a PATH set with
// SetPlistPATH replaces the fixed fallback list in the plist.
func TestBuildCronPlistXML_UsesPlistPATH(t *testing.T) {
	syncer := newCronSyncerWithManager(t.TempDir(), newMockManager())
	syncer.SetPlistPATH("/x/bin:/usr/bin")

	cronCfg := config.CronConfig{ID: "test-uuid-path", Schedule: "0 9 * * *", Prompt: "test"}
	xmlData, err := syncer.buildCronPlistXML("test-job", cronCfg, "agenc-cron.test-uuid-path", "/usr/bin/agenc")
	if err != nil {
		t.Fatalf("buildCronPlistXML failed: %v", err)
	}
	xmlStr := string(xmlData)
	if !strings.Contains(xmlStr, "<key>PATH</key>") {
		t.Fatalf("no PATH key in plist:\n%s", xmlStr)
	}
	if !strings.Contains(xmlStr, "<string>/x/bin:/usr/bin</string>") {
		t.Errorf("expected plist PATH '/x/bin:/usr/bin', got:\n%s", xmlStr)
	}
	if strings.Contains(xmlStr, fallbackCronPATH) {
		t.Errorf("fallback PATH present although a plist PATH was set:\n%s", xmlStr)
	}
}

// TestBuildCronPlistXML_NamespacedIncludesAgencDirpath verifies that a
// non-default namespace still gets AGENC_DIRPATH alongside HOME/USER/PATH.
func TestBuildCronPlistXML_NamespacedIncludesAgencDirpath(t *testing.T) {
	t.Setenv("HOME", "/Users/testuser")
	t.Setenv("USER", "testuser")

	// Use a temp dir as agencDirpath — this is not the default, so it will
	// produce a non-empty namespace suffix.
	customDirpath := t.TempDir()
	if config.GetNamespaceSuffix(customDirpath) == "" {
		t.Fatalf("test precondition: expected non-empty namespace suffix for custom dirpath %q", customDirpath)
	}

	mock := newMockManager()
	syncer := newCronSyncerWithManager(customDirpath, mock)

	cronCfg := config.CronConfig{
		ID:       "test-uuid-namespaced",
		Schedule: "0 9 * * *",
		Prompt:   "test",
	}

	xmlData, err := syncer.buildCronPlistXML("test-job", cronCfg, "agenc-xxx-cron.test-uuid-namespaced", "/usr/bin/agenc")
	if err != nil {
		t.Fatalf("buildCronPlistXML failed: %v", err)
	}

	xmlStr := string(xmlData)
	for _, requiredKey := range []string{"HOME", "USER", "PATH", "AGENC_DIRPATH"} {
		if !strings.Contains(xmlStr, "<key>"+requiredKey+"</key>") {
			t.Errorf("expected %s in EnvironmentVariables, got:\n%s", requiredKey, xmlStr)
		}
	}
	if !strings.Contains(xmlStr, "<string>"+customDirpath+"</string>") {
		t.Errorf("expected AGENC_DIRPATH value %q in plist XML, got:\n%s", customDirpath, xmlStr)
	}
}
