package server

import (
	"net/http"
	"os"
	"sort"
	"sync"
)

// The values of WriteableCopyResponse.Status.
const (
	// writeableCopyStatusOK means the working tree is clean and HEAD is what
	// origin had at the last fetch.
	writeableCopyStatusOK = "ok"
	// writeableCopyStatusUncommitted and writeableCopyStatusUnsynced are normal
	// for a few seconds after an edit; a tick clears them.
	writeableCopyStatusUncommitted = "uncommitted"
	writeableCopyStatusUnsynced    = "unsynced"
	// writeableCopyStatusPaused means a failure is on record and was notified.
	writeableCopyStatusPaused  = "paused"
	writeableCopyStatusMissing = "missing"
	// writeableCopyStatusUnknown means git could not say.
	writeableCopyStatusUnknown = "unknown"
)

// WriteableCopyResponse is the JSON shape returned for each writeable copy
// from GET /writeable-copies.
type WriteableCopyResponse struct {
	RepoName       string `json:"repo_name"`
	Path           string `json:"path"`
	Status         string `json:"status"`                    // one of the writeableCopyStatus constants
	Detail         string `json:"detail,omitempty"`          // what is not synced, when Status is "uncommitted", "unsynced" or "unknown"
	PausedReason   string `json:"paused_reason,omitempty"`   // populated when Status == "paused"
	NotificationID string `json:"notification_id,omitempty"` // pause-linked notification (when paused)
	PausedAt       string `json:"paused_at,omitempty"`
}

func (s *Server) handleListWriteableCopies(w http.ResponseWriter, r *http.Request) error {
	cfg := s.getConfig()
	all := cfg.GetAllWriteableCopies()

	pauses, err := s.db.ListPauses()
	if err != nil {
		s.logger.Printf("ListPauses failed: %v", err)
		return newHTTPErrorf(http.StatusInternalServerError, "failed to list pauses: %v", err)
	}
	pauseByRepo := make(map[string]string)
	pauseReasonByRepo := make(map[string]string)
	pauseAtByRepo := make(map[string]string)
	for _, p := range pauses {
		pauseByRepo[p.RepoName] = p.NotificationID
		pauseReasonByRepo[p.RepoName] = p.PausedReason
		pauseAtByRepo[p.RepoName] = p.PausedAt.UTC().Format("2006-01-02T15:04:05Z07:00")
	}

	gc := s.gitCommander
	if gc == nil {
		gc = newRealGit()
	}
	out := make([]WriteableCopyResponse, 0, len(all))
	for repoName, path := range all {
		entry := WriteableCopyResponse{
			RepoName: repoName,
			Path:     path,
		}
		if _, err := os.Stat(path); err != nil {
			entry.Status = writeableCopyStatusMissing
		} else if notifID, paused := pauseByRepo[repoName]; paused {
			entry.Status = writeableCopyStatusPaused
			entry.PausedReason = pauseReasonByRepo[repoName]
			entry.NotificationID = notifID
			entry.PausedAt = pauseAtByRepo[repoName]
		}
		out = append(out, entry)
	}

	// Each remaining copy is inspected on disk, side by side because every one
	// costs a few git processes.
	var wg sync.WaitGroup
	for i := range out {
		if out[i].Status != "" {
			continue
		}
		wg.Add(1)
		go func(entry *WriteableCopyResponse) {
			defer wg.Done()
			entry.Status, entry.Detail = describeWriteableCopySync(gc, entry.Path)
			if since, isStalled := s.stalledSince(entry.RepoName); isStalled && entry.Status == writeableCopyStatusOK {
				// Clean, but against a remote nobody has looked at since.
				entry.Status = writeableCopyStatusUnsynced
				entry.Detail = "no sync pass since " + since.UTC().Format("2006-01-02T15:04:05Z07:00")
			}
		}(&out[i])
	}
	wg.Wait()

	sort.Slice(out, func(i, j int) bool { return out[i].RepoName < out[j].RepoName })

	writeJSON(w, http.StatusOK, out)
	return nil
}
