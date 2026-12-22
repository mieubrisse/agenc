package server

import (
	"context"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mieubrisse/stacktrace"

	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/database"
	"github.com/odyssey/agenc/internal/launchd"
	"github.com/odyssey/agenc/internal/rex"
	"github.com/odyssey/agenc/internal/terminal"
	"github.com/odyssey/agenc/internal/tmux"
	"github.com/odyssey/agenc/internal/version"
)

// Server is the AgenC HTTP server that manages missions and background loops.
type Server struct {
	agencDirpath  string
	socketPath    string
	logger        *log.Logger
	requestLogger *slog.Logger
	httpServer    *http.Server
	listener      net.Listener
	db            *database.DB

	// titleLocks holds one *sync.Mutex per mission ID. reconcileTmuxWindowTitle
	// holds a mission's lock while it composes and applies that mission's
	// title, so a status change and a summary or /rename reconcile cannot
	// overwrite each other with stale state. See lockMissionTitle.
	titleLocks sync.Map

	// terminal performs the mission pane and window operations the server
	// needs (pool windows, linking, titles, keys, respawn). Production uses the
	// tmux backend; tests inject a terminal.Fake. keybindings_writer.go still
	// calls the tmux package directly (M4).
	terminal terminal.Backend

	// Background loop state
	repoUpdateCycleCount int
	cronSyncer           *CronSyncer

	// cronMissedFireSettleUntil holds off missed-firing judgments after the
	// machine wakes from sleep, while launchd replays the fires it deferred.
	// Written and read only by the cron health loop goroutine.
	cronMissedFireSettleUntil time.Time

	// cachedConfig holds the most recent parsed AgencConfig, updated by the
	// config watcher. Reads are lock-free via atomic.Pointer; only the config
	// watcher goroutine writes.
	cachedConfig atomic.Pointer[config.AgencConfig]

	// Repo update worker
	repoUpdateCh chan repoUpdateRequest

	// Writeable-copy reconcile worker
	writeableCopyReconcileCh chan writeableCopyReconcileRequest

	// gitCommander is the GitCommander used by writeable-copy logic. Tests
	// inject a fake; production leaves this nil and falls back to realGit.
	gitCommander GitCommander

	// writeableCopyWatchers tracks per-repo watcher goroutines.
	writeableCopyWatchers *writeableCopyWatchers

	// consecutivePushRefusals counts, per writeable copy, how many times in a
	// row the remote has refused a push that a fetch proved was lossless to
	// retry. It is what separates a transient refusal from a standing one — see
	// maxConsecutivePushRefusals. Deliberately in-memory: a server restart
	// re-establishes the count within minutes, and persisting it would outlive
	// the condition it describes.
	consecutivePushRefusalsMu sync.Mutex
	consecutivePushRefusals   map[string]int

	// lastRebaseAttempts records, per writeable copy, when a rebase was last
	// attempted and against which remote tip. The sweep ticks every minute and
	// a rebase is the one operation here too expensive to repeat at that rate —
	// see rebaseGateFor. In-memory for the same reason as the refusal count: a
	// restart costs one extra attempt, which is self-limiting.
	lastRebaseAttemptsMu sync.Mutex
	lastRebaseAttempts   map[string]rebaseAttempt

	// uncommittedWork records, per writeable copy, work the loop has been
	// unable to commit: since when, and when to try again. See
	// writeable_copies_uncommitted.go. In-memory for the same reason; a restart
	// only starts the grace period over.
	uncommittedWorkMu sync.Mutex
	uncommittedWork   map[string]uncommittedWork

	// fetchFailures records, per writeable copy, the current run of failed
	// fetches. See writeable_copies_fetch_failures.go. In-memory for the same
	// reason.
	fetchFailuresMu sync.Mutex
	fetchFailures   map[string]fetchFailureRun

	// syncPasses records, per writeable copy, when a sync pass last ended, and
	// runningSyncPasses when each one in progress started, for the watchdog that
	// notices when passes stop. See writeable_copies_watchdog.go. In-memory for the same
	// reason.
	syncPassesMu      sync.Mutex
	syncPasses        map[string]syncPassWatch
	runningSyncPasses map[string]time.Time

	// summaryBackoff holds, per session, how long the auto-summarizer waits
	// before retrying a session whose summary failed. Its zero value is ready
	// to use. See summary_backoff.go.
	summaryBackoff summaryBackoff

	// stashInProgress is set while a stash push or pop is running.
	// Mutating mission endpoints return 503 while this is true.
	stashInProgress atomic.Bool

	// loopHealth tracks the status of each background loop goroutine.
	// Values are "running", "stopped", or "crashed".
	loopHealth sync.Map

	// claudeJSONMu serializes AgenC's own writes to the shared ~/.claude.json.
	// Concurrent POST /missions handlers run in separate goroutines; this mutex
	// prevents interleaved read-modify-write cycles within AgenC itself
	// (independent of Claude's own lock-free writes to the same file).
	claudeJSONMu sync.Mutex

	// reloadsInProgress holds missionIDs currently being reloaded.
	// Acquired via tryAcquireReloadLock to prevent concurrent reloads of the
	// same mission from interleaving (which would race on stopWrapper and
	// respawn-pane). Different missions reload concurrently — the lock is
	// per-mission, not global.
	reloadsInProgress sync.Map

	// pendingReloads holds missionID -> follow-up prompt for async reload
	// requests waiting for claude to become idle. The prompt fires the next
	// time the wrapper notifies POST /missions/{id}/claude-idle (or
	// immediately at queue time if claude is already idle). Latest-wins:
	// a second async reload for the same mission overwrites the first prompt.
	pendingReloads sync.Map

	// lastRequestAt (unix nanoseconds) and inFlightRequests are maintained by
	// trackRequestActivity. A test-environment server reads them to decide it
	// has gone quiet and can exit (see test_env_shutdown.go).
	lastRequestAt    atomic.Int64
	inFlightRequests atomic.Int64

	// agencDirInfo is the agenc directory as it was when Run started. Nil if
	// it could not be read. Written once before any goroutine starts.
	agencDirInfo os.FileInfo

	// shellPATHReady is closed when resolving PATH from the user's shell has
	// finished, whether or not it succeeded (see shell_path.go). Set once in
	// Run before any goroutine starts; nil when Run was not called, which
	// waitForShellPATH treats as ready.
	shellPATHReady chan struct{}

	// shellPATHState records what shell PATH resolution decided, for GET
	// /doctor; see shellPATHReport.
	shellPATHState atomic.Pointer[shellPATHStatus]

	// cronSyncMu serialises cron syncs; see syncCachedCrons.
	cronSyncMu sync.Mutex
}

// NewServer creates a new Server instance.
func NewServer(agencDirpath string, socketPath string, logger *log.Logger) *Server {
	return &Server{
		agencDirpath:             agencDirpath,
		socketPath:               socketPath,
		logger:                   logger,
		terminal:                 newTerminalBackend(agencDirpath, logger),
		cronSyncer:               NewCronSyncer(agencDirpath),
		repoUpdateCh:             make(chan repoUpdateRequest, repoUpdateChannelSize),
		writeableCopyReconcileCh: make(chan writeableCopyReconcileRequest, writeableCopyReconcileChannelSize),
	}
}

// newTerminalBackend builds the backend config.yml's terminalBackend names.
// It is read once, here at server construction, so changing the key takes
// effect only after `agenc server stop` (the next command restarts the server).
//
// Only that one key is read (config.ReadTerminalBackend), never the full
// validated config: a Rex user with an unrelated config mistake must not get
// a tmux server, whose startup pane reconciliation would clear every Rex pane
// and orphan the missions. tmux is the default; a missing, unknown or
// unreadable value logs a warning and falls back to tmux.
func newTerminalBackend(agencDirpath string, logger *log.Logger) terminal.Backend {
	poolSessionName := config.GetPoolSessionName(agencDirpath)
	backend, err := config.ReadTerminalBackend(agencDirpath)
	if err != nil {
		logger.Printf("Warning: could not read terminalBackend from config, using tmux: %v", err)
		return tmux.NewBackend(poolSessionName, logger)
	}
	switch backend {
	case config.TerminalBackendRex:
		logger.Printf("Terminal backend: rex")
		return rex.NewBackend(poolSessionName, config.GetRexPoolIDFilepath(agencDirpath), logger)
	case "", config.TerminalBackendTmux:
		return tmux.NewBackend(poolSessionName, logger)
	default:
		logger.Printf("Warning: unknown terminalBackend %q, using tmux", backend)
		return tmux.NewBackend(poolSessionName, logger)
	}
}

// getConfig returns the cached AgencConfig. Returns an empty config if the
// cache has not been populated yet (should not happen after startup).
func (s *Server) getConfig() *config.AgencConfig {
	cfg := s.cachedConfig.Load()
	if cfg == nil {
		return &config.AgencConfig{}
	}
	return cfg
}

// runLoop runs a named background loop function with panic recovery and health tracking.
// On normal return, the loop is marked "stopped". On panic, it is marked "crashed"
// and the panic is logged — the loop is NOT restarted.
func (s *Server) runLoop(name string, wg *sync.WaitGroup, ctx context.Context, fn func(ctx context.Context)) {
	wg.Add(1)
	s.loopHealth.Store(name, "running")
	defer func() {
		if r := recover(); r != nil {
			s.logger.Printf("PANIC in background loop %q: %v", name, r)
			s.loopHealth.Store(name, "crashed")
		} else {
			s.loopHealth.Store(name, "stopped")
		}
		wg.Done()
	}()
	fn(ctx)
}

// Run starts the HTTP server on the unix socket and blocks until ctx is cancelled.
// It performs graceful shutdown when the context is cancelled. A
// test-environment server may also end the run itself once it has nothing left
// to serve (see runTestEnvShutdownLoop).
func (s *Server) Run(ctx context.Context) error {
	ctx, shutdown := context.WithCancel(ctx)
	defer shutdown()

	// Record which directory this server serves before anything else touches
	// it, so a later replacement at the same path is recognizable (see
	// OwnsAgencDir). If the stat fails, the lock acquisition below fails too.
	if info, err := os.Stat(s.agencDirpath); err == nil {
		s.agencDirInfo = info
	}

	// Acquire singleton lock — only one server process may run at a time.
	lockFilepath := config.GetServerLockFilepath(s.agencDirpath)
	lockFile, err := tryAcquireServerLock(lockFilepath)
	if err != nil {
		if err == ErrServerLocked {
			return ErrServerLocked
		}
		return stacktrace.Propagate(err, "failed to acquire server lock")
	}
	defer lockFile.Close()

	// Resolve PATH from the user's shell in the background. Serving starts
	// without waiting; the users of PATH wait via waitForShellPATH.
	s.startShellPATHResolution(ctx)

	// Open the database
	dbFilepath := config.GetDatabaseFilepath(s.agencDirpath)
	db, err := database.Open(dbFilepath)
	if err != nil {
		return stacktrace.Propagate(err, "failed to open database")
	}
	s.db = db
	defer s.db.Close()

	// Open structured request log
	requestsLogFilepath := config.GetServerRequestsLogFilepath(s.agencDirpath)
	requestsLogFile, err := os.OpenFile(requestsLogFilepath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return stacktrace.Propagate(err, "failed to open requests log file")
	}
	defer requestsLogFile.Close()
	s.requestLogger = slog.New(slog.NewJSONHandler(requestsLogFile, nil))

	// Clean up stale socket file from a previous run
	if err := os.Remove(s.socketPath); err != nil && !os.IsNotExist(err) {
		return stacktrace.Propagate(err, "failed to remove stale socket file '%s'", s.socketPath)
	}

	listener, err := net.Listen("unix", s.socketPath)
	if err != nil {
		return stacktrace.Propagate(err, "failed to listen on unix socket '%s'", s.socketPath)
	}
	s.listener = listener

	// Restrict socket permissions
	if err := os.Chmod(s.socketPath, 0600); err != nil {
		listener.Close()
		return stacktrace.Propagate(err, "failed to set socket permissions")
	}

	mux := http.NewServeMux()
	s.registerRoutes(mux)

	s.httpServer = &http.Server{
		Handler: s.trackRequestActivity(mux),
	}
	s.lastRequestAt.Store(time.Now().UnixNano())

	s.logger.Printf("Server listening on %s", s.socketPath)

	// Ensure the tmux pool session exists for mission windows
	if err := s.terminal.EnsurePool(); err != nil {
		s.logger.Printf("Warning: failed to create tmux pool session: %v", err)
	}

	// Reconcile tmux pane IDs with actual pool state
	s.reconcilePaneIDs()

	// Verify launchctl is available (required for cron scheduling)
	if err := launchd.VerifyLaunchctlAvailable(); err != nil {
		s.logger.Printf("Warning: %v - cron scheduling will not work", err)
	}

	// Load config and perform initial cron sync on startup
	s.loadConfigOnStartup(ctx)

	// One-shot boot-time trust migration + reconcile (State Y). Seeds a trust
	// entry into the real ~/.claude.json for every existing mission's agent dir
	// (so in-flight missions respawn without a trust dialog after the flip) and
	// prunes stale entries left by deleted/archived missions. This is both the
	// existing-mission migration and the trust-drift check-loop. Log loudly and
	// continue on error (P-4) — a failed reconcile only means a possible one-time
	// trust dialog on respawn, not data loss.
	if err := s.reconcileMissionTrust(); err != nil {
		s.logger.Printf("ERROR: boot-time trust reconcile failed: %v (in-flight missions may hit a one-time trust dialog on respawn)", err)
	}

	var wg sync.WaitGroup

	// Start HTTP server in a goroutine
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := s.httpServer.Serve(listener); err != http.ErrServerClosed {
			s.logger.Printf("HTTP server error: %v", err)
		}
	}()

	// Start background loops with panic recovery
	go s.runLoop("repo-update-worker", &wg, ctx, s.runRepoUpdateWorker)
	go s.runLoop("repo-update-loop", &wg, ctx, s.runRepoUpdateLoop)
	go s.runLoop("config-auto-commit", &wg, ctx, s.runConfigAutoCommitLoop)
	go s.runLoop("config-watcher", &wg, ctx, s.runConfigWatcherLoop)
	go s.runLoop("keybindings-writer", &wg, ctx, s.runKeybindingsWriterLoop)
	go s.runLoop("idle-timeout", &wg, ctx, s.runIdleTimeoutLoop)
	go s.runLoop("file-watcher", &wg, ctx, s.runFileWatcherLoop)
	go s.runLoop("custom-title", &wg, ctx, s.runCustomTitleLoop)
	go s.runLoop("auto-summary", &wg, ctx, s.runAutoSummaryLoop)
	go s.runLoop("search-indexer", &wg, ctx, s.runSearchIndexerLoop)
	go s.runLoop(writeableCopyReconcileLoopName, &wg, ctx, s.runWriteableCopyReconcileWorker)
	go s.runLoop(writeableCopySweepLoopName, &wg, ctx, s.runWriteableCopySweepLoop)
	go s.runLoop("writeable-copy-watchdog", &wg, ctx, s.runWriteableCopyWatchdogLoop)
	go s.runLoop("cron-health", &wg, ctx, s.runCronHealthLoop)
	s.startTestEnvShutdownLoopIfApplicable(ctx, &wg, shutdown)

	// Bootstrap writeable copies: clone if missing, install watchers, and
	// enqueue an initial reconcile per copy. Subsequent config changes are
	// handled by the config watcher (config_watcher.go).
	s.reconcileWriteableCopiesFromConfig(ctx)

	// Wait for context cancellation, then gracefully shut down
	<-ctx.Done()
	s.logger.Println("Server shutting down...")

	if err := s.httpServer.Shutdown(context.Background()); err != nil {
		s.logger.Printf("HTTP server shutdown error: %v", err)
	}

	wg.Wait()
	if !s.OwnsAgencDir() {
		s.logger.Println("Agenc directory was replaced; leaving the socket at its path to the server that now owns it")
	} else if err := os.Remove(s.socketPath); err != nil && !os.IsNotExist(err) {
		s.logger.Printf("Warning: failed to remove socket file on shutdown: %v", err)
	}
	s.logger.Println("Server stopped")

	return nil
}

// OwnsAgencDir reports whether the agenc directory path still refers to the
// directory this server started serving. It is false once that directory has
// been removed and something else created at the same path — typically a new
// test environment whose own server now keeps its socket and PID file there.
// A server exiting in that state must not remove files by path, or it deletes
// the new server's. True when the startup identity is unknown or the current
// one cannot be read, which keeps the removal behavior from before KEV-79.
func (s *Server) OwnsAgencDir() bool {
	if s.agencDirInfo == nil {
		return true
	}
	currentInfo, err := os.Stat(s.agencDirpath)
	if err != nil {
		return true
	}
	return os.SameFile(s.agencDirInfo, currentInfo)
}

// loadConfigOnStartup reads and caches the config, then performs the initial
// cron sync in a goroutine: the sync waits for shell PATH resolution so plists
// get the user's PATH, and start-up must not wait with it. A shutdown during
// the wait skips the sync.
func (s *Server) loadConfigOnStartup(ctx context.Context) {
	cfg, _, err := config.ReadAgencConfig(s.agencDirpath)
	if err != nil {
		s.logger.Printf("Failed to read config on startup: %v", err)
		return
	}

	s.cachedConfig.Store(cfg)

	if len(cfg.Crons) == 0 {
		s.logger.Println("Cron syncer: no cron jobs configured")
		return
	}

	go func() {
		s.waitForShellPATH()
		if ctx.Err() != nil {
			return
		}
		if err := s.syncCachedCrons(); err != nil {
			s.logger.Printf("Failed to sync crons on startup: %v", err)
		}
	}()
}

// syncCachedCrons syncs the crons of the latest cached config to launchd. The
// cache is read and the sync run under cronSyncMu, so syncs are serialised and
// each one uses the newest config stored before it began. That does not stop
// every reordering: the config watcher reads config.yml and stores it outside
// cronSyncMu, so it can store, and then sync, a config older than one a cron
// endpoint has just written, briefly unloading a cron just added. The
// endpoint's write fires the watcher again, so the newer config is synced
// about ingestDebounce (500ms) later.
func (s *Server) syncCachedCrons() error {
	s.cronSyncMu.Lock()
	defer s.cronSyncMu.Unlock()
	return s.cronSyncer.SyncCronsToLaunchd(s.getConfig().Crons, s.logger)
}

func (s *Server) registerRoutes(mux *http.ServeMux) {
	mux.Handle("GET /health", appHandler(s.requestLogger, s.handleHealth))
	mux.Handle("GET /doctor", appHandler(s.requestLogger, s.handleDoctor))
	mux.Handle("GET /server/logs", appHandler(s.requestLogger, s.handleServerLogs))
	mux.Handle("GET /missions", appHandler(s.requestLogger, s.handleListMissions))
	mux.Handle("GET /missions/search", appHandler(s.requestLogger, s.handleSearchMissions))
	mux.Handle("POST /missions", appHandler(s.requestLogger, s.sleepGuard(s.stashGuard(s.handleCreateMission))))
	mux.Handle("GET /missions/{id}", appHandler(s.requestLogger, s.handleGetMission))
	mux.Handle("POST /missions/{id}/attach", appHandler(s.requestLogger, s.stashGuard(s.handleAttachMission)))
	mux.Handle("POST /missions/{id}/detach", appHandler(s.requestLogger, s.stashGuard(s.handleDetachMission)))
	mux.Handle("POST /missions/{id}/send-keys", appHandler(s.requestLogger, s.handleSendKeys))
	mux.Handle("POST /missions/{id}/paste", appHandler(s.requestLogger, s.handlePaste))
	mux.Handle("POST /missions/{id}/stop", appHandler(s.requestLogger, s.stashGuard(s.handleStopMission)))
	mux.Handle("DELETE /missions/{id}", appHandler(s.requestLogger, s.stashGuard(s.handleDeleteMission)))
	mux.Handle("POST /missions/{id}/reload", appHandler(s.requestLogger, s.stashGuard(s.handleReloadMission)))
	mux.Handle("POST /missions/{id}/claude-idle", appHandler(s.requestLogger, s.handleClaudeIdle))
	mux.Handle("POST /missions/{id}/status-changed", appHandler(s.requestLogger, s.handleStatusChanged))
	mux.Handle("POST /missions/{id}/archive", appHandler(s.requestLogger, s.stashGuard(s.handleArchiveMission)))
	mux.Handle("POST /missions/{id}/unarchive", appHandler(s.requestLogger, s.stashGuard(s.handleUnarchiveMission)))
	mux.Handle("POST /missions/{id}/heartbeat", appHandler(s.requestLogger, s.handleHeartbeat))
	mux.Handle("POST /missions/{id}/prompt", appHandler(s.requestLogger, s.handleRecordPrompt))
	mux.Handle("PATCH /missions/{id}", appHandler(s.requestLogger, s.stashGuard(s.handleUpdateMission)))
	mux.Handle("GET /sessions", appHandler(s.requestLogger, s.handleListSessions))
	mux.Handle("GET /sessions/{id}", appHandler(s.requestLogger, s.handleGetSession))
	mux.Handle("PATCH /sessions/{id}", appHandler(s.requestLogger, s.handleUpdateSession))
	mux.Handle("GET /repos", appHandler(s.requestLogger, s.handleListRepos))
	mux.Handle("POST /repos", appHandler(s.requestLogger, s.handleAddRepo))
	mux.Handle("DELETE /repos/", appHandler(s.requestLogger, s.handleRemoveRepo))
	// Repo actions (push-event, mv) use a catch-all prefix since repo names
	// contain slashes; handleRepoAction dispatches by URL suffix.
	mux.Handle("POST /repos/", appHandler(s.requestLogger, s.handleRepoAction))

	// Stash endpoints — push and pop are wrapped in stashGuard so they cannot
	// race with each other (e.g., pop arriving while push's background goroutine
	// is still stopping wrappers).
	mux.Handle("GET /stash", appHandler(s.requestLogger, s.handleListStashes))
	mux.Handle("POST /stash/push", appHandler(s.requestLogger, s.stashGuard(s.handlePushStash)))
	mux.Handle("POST /stash/pop", appHandler(s.requestLogger, s.stashGuard(s.handlePopStash)))

	// Cron endpoints
	mux.Handle("GET /crons", appHandler(s.requestLogger, s.handleListCrons))
	mux.Handle("POST /crons", appHandler(s.requestLogger, s.sleepGuard(s.handleCreateCron)))
	mux.Handle("PATCH /crons/{name}", appHandler(s.requestLogger, s.handleUpdateCron))
	mux.Handle("DELETE /crons/{name}", appHandler(s.requestLogger, s.handleDeleteCron))
	mux.Handle("GET /crons/{id}/logs", appHandler(s.requestLogger, s.handleCronLogs))

	// Sleep mode config endpoints
	mux.Handle("GET /config/sleep/windows", appHandler(s.requestLogger, s.handleListSleepWindows))
	mux.Handle("POST /config/sleep/windows", appHandler(s.requestLogger, s.handleAddSleepWindow))
	mux.Handle("DELETE /config/sleep/windows/{index}", appHandler(s.requestLogger, s.handleRemoveSleepWindow))

	// Notifications
	mux.Handle("GET /notifications", appHandler(s.requestLogger, s.handleListNotifications))
	mux.Handle("POST /notifications", appHandler(s.requestLogger, s.handleCreateNotification))
	mux.Handle("GET /notifications/unread-count", appHandler(s.requestLogger, s.handleCountUnreadNotifications))
	mux.Handle("GET /notifications/{id}", appHandler(s.requestLogger, s.handleGetNotification))
	mux.Handle("POST /notifications/{id}/read", appHandler(s.requestLogger, s.handleMarkNotificationRead))
	mux.Handle("POST /notifications/{id}/unread", appHandler(s.requestLogger, s.handleMarkNotificationUnread))

	// Writeable copies
	mux.Handle("GET /writeable-copies", appHandler(s.requestLogger, s.handleListWriteableCopies))
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) error {
	loops := make(map[string]string)
	s.loopHealth.Range(func(key, value any) bool {
		loops[key.(string)] = value.(string)
		return true
	})

	status := "ok"
	for _, loopStatus := range loops {
		if loopStatus == "crashed" {
			status = "degraded"
			break
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status":  status,
		"version": version.Version,
		"loops":   loops,
	})
	return nil
}
