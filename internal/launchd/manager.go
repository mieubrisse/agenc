package launchd

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/mieubrisse/stacktrace"
)

// Manager wraps launchctl operations.
type Manager struct {
	timeout time.Duration
}

// NewManager creates a new Manager with a default timeout of 30 seconds.
func NewManager() *Manager {
	return &Manager{
		timeout: 30 * time.Second,
	}
}

// `launchctl load` and `launchctl unload` exit 0 when launchd refuses them, and
// say so only in what they print.
const (
	loadRefusedMarker   = "Load failed"
	unloadRefusedMarker = "Unload failed"
)

// unloadPollInterval paces waitUntilUnloaded.
const unloadPollInterval = 100 * time.Millisecond

// labelForPlistPath returns the label of the job a cron plist defines. AgenC
// names every cron plist after its label. The name is used rather than the
// contents because the file may be missing or unreadable.
func labelForPlistPath(plistPath string) string {
	return strings.TrimSuffix(filepath.Base(plistPath), ".plist")
}

// LoadPlist loads a cron's plist file into launchd. It returns an error unless
// launchd accepted the plist and now has the job.
func (m *Manager) LoadPlist(plistPath string) error {
	ctx, cancel := context.WithTimeout(context.Background(), m.timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "launchctl", "load", plistPath)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return stacktrace.Propagate(err, "failed to load plist %s: %s", plistPath, string(output))
	}

	// Checked before IsLoaded, which cannot see every refusal: launchd refuses
	// a load while an earlier job with the same label is still exiting, and
	// lists that job until it has gone.
	if strings.Contains(string(output), loadRefusedMarker) {
		return stacktrace.NewError("launchd refused to load plist %s: %s", plistPath, string(output))
	}

	label := labelForPlistPath(plistPath)
	loaded, err := m.IsLoaded(label)
	if err != nil {
		return stacktrace.Propagate(err, "could not confirm that launchd loaded plist %s", plistPath)
	}
	if !loaded {
		return stacktrace.NewError("launchd does not have job '%s' after loading plist %s: %s", label, plistPath, string(output))
	}

	return nil
}

// UnloadPlist unloads a cron's plist file from launchd, and returns once launchd
// no longer has the job. A job that was not loaded is not an error.
func (m *Manager) UnloadPlist(plistPath string) error {
	ctx, cancel := context.WithTimeout(context.Background(), m.timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "launchctl", "unload", plistPath)
	output, err := cmd.CombinedOutput()
	if err != nil {
		// Ignore errors if the plist is not loaded
		if strings.Contains(string(output), "Could not find specified service") {
			return nil
		}
		return stacktrace.Propagate(err, "failed to unload plist %s: %s", plistPath, string(output))
	}

	label := labelForPlistPath(plistPath)
	if strings.Contains(string(output), unloadRefusedMarker) {
		// launchctl prints the same refusal for a job that is not loaded.
		loaded, err := m.IsLoaded(label)
		if err != nil {
			return stacktrace.Propagate(err, "could not confirm that launchd unloaded plist %s", plistPath)
		}
		if loaded {
			return stacktrace.NewError("launchd refused to unload plist %s: %s", plistPath, string(output))
		}
		return nil
	}

	return m.waitUntilUnloaded(label)
}

// waitUntilUnloaded blocks until launchd no longer has the job, for up to the
// manager's timeout. On macOS 27 an accepted unload returns only once the job
// has exited, so the first check normally ends the wait. The wait is there so
// that a job still exiting is not reported as a failed unload.
func (m *Manager) waitUntilUnloaded(label string) error {
	deadline := time.Now().Add(m.timeout)
	for {
		loaded, err := m.IsLoaded(label)
		if err == nil && !loaded {
			return nil
		}
		if time.Now().After(deadline) {
			if err != nil {
				return stacktrace.Propagate(err, "could not confirm within %v that launchd unloaded job '%s'", m.timeout, label)
			}
			return stacktrace.NewError("launchd still has job '%s' %v after unloading it", label, m.timeout)
		}
		time.Sleep(unloadPollInterval)
	}
}

// IsLoaded checks if a job with the given label is loaded in launchd.
func (m *Manager) IsLoaded(label string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), m.timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "launchctl", "list", label)
	output, err := cmd.CombinedOutput()
	if err == nil {
		return true, nil
	}

	// "Could not find service" means the job is not loaded — not an error
	if strings.Contains(string(output), "Could not find service") {
		return false, nil
	}

	return false, stacktrace.Propagate(err, "failed to check if job '%s' is loaded: %s", label, string(output))
}

// RemovePlist removes a plist file from both launchd and the filesystem.
// CRITICAL: unloads from launchd first, then deletes the file.
func (m *Manager) RemovePlist(plistPath string) error {
	// Step 1: Unload from launchd. launchd refuses to unload a loaded job whose
	// plist it cannot read, so fall back to removing the job by its label.
	if err := m.UnloadPlist(plistPath); err != nil {
		if removeErr := m.RemoveJobByLabel(labelForPlistPath(plistPath)); removeErr != nil {
			return stacktrace.Propagate(err, "failed to unload plist before deletion (removing the job by label also failed: %v)", removeErr)
		}
	}

	// Step 2: Delete the file
	if err := os.Remove(plistPath); err != nil {
		// Ignore "file not found" errors
		if !os.IsNotExist(err) {
			return stacktrace.Propagate(err, "failed to delete plist file")
		}
	}

	return nil
}

// ListAgencCronJobs returns a list of all agenc cron job labels currently loaded in launchd.
// Checks both the current prefix and the legacy prefix (agenc-cron-).
// cronPlistPrefix is the namespace-aware prefix (e.g., "agenc-cron." or "agenc-a1b2c3d4-cron.").
func (m *Manager) ListAgencCronJobs(cronPlistPrefix string) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), m.timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "launchctl", "list")
	var out bytes.Buffer
	cmd.Stdout = &out

	if err := cmd.Run(); err != nil {
		return nil, stacktrace.Propagate(err, "failed to list launchd jobs")
	}

	var cronJobs []string
	lines := strings.Split(out.String(), "\n")
	for _, line := range lines {
		// Each line format: "PID\tStatus\tLabel"
		fields := strings.Fields(line)
		if len(fields) >= 3 {
			label := fields[2]
			if strings.HasPrefix(label, cronPlistPrefix) || strings.HasPrefix(label, LegacyCronPlistPrefix) {
				cronJobs = append(cronJobs, label)
			}
		}
	}

	return cronJobs, nil
}

// VerifyLaunchctlAvailable checks if launchctl is available on the system.
func VerifyLaunchctlAvailable() error {
	cmd := exec.Command("launchctl", "version")
	if err := cmd.Run(); err != nil {
		return stacktrace.NewError("launchctl not available (required for cron scheduling)")
	}
	return nil
}

// removeExitCodeNoSuchJob is how `launchctl remove` reports a label launchd does
// not have (ESRCH). It prints nothing in that case, so there is no text to match.
const removeExitCodeNoSuchJob = 3

// RemoveJobByLabel removes a job by its label (unloads it from launchd).
// It returns without waiting for the job's process to exit, and launchd keeps
// the job, as IsLoaded reports, until it has.
// This is useful for cleaning up orphaned jobs when the plist file no longer exists.
func (m *Manager) RemoveJobByLabel(label string) error {
	ctx, cancel := context.WithTimeout(context.Background(), m.timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "launchctl", "remove", label)
	output, err := cmd.CombinedOutput()
	if err != nil {
		// Ignore errors if the service is not found
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == removeExitCodeNoSuchJob {
			return nil
		}
		return stacktrace.Propagate(err, "failed to remove job %s: %s", label, string(output))
	}

	return nil
}

// GetPlistPathForLabel returns the expected plist file path for a given label.
// cronPlistPrefix is the namespace-aware prefix (e.g., "agenc-cron." or "agenc-a1b2c3d4-cron.").
func GetPlistPathForLabel(cronPlistPrefix string, label string) (string, error) {
	var cronID string
	if strings.HasPrefix(label, cronPlistPrefix) {
		cronID = strings.TrimPrefix(label, cronPlistPrefix)
	} else {
		// Legacy label format: agenc-cron-{name}
		cronID = strings.TrimPrefix(label, LegacyCronPlistPrefix)
	}
	filename := CronToPlistFilename(cronPlistPrefix, cronID)
	dirpath, err := PlistDirpath()
	if err != nil {
		return "", stacktrace.Propagate(err, "failed to get plist directory")
	}
	return filepath.Join(dirpath, filename), nil
}
