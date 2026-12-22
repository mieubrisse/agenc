package cmd

import (
	"testing"

	"github.com/odyssey/agenc/internal/server"
)

func TestFormatWriteableCopyStatus(t *testing.T) {
	cases := []struct {
		copy       server.WriteableCopyResponse
		wantStatus string
		wantDetail string
	}{
		{server.WriteableCopyResponse{Status: "ok"}, "✅ ok", "--"},
		{server.WriteableCopyResponse{Status: "paused", PausedReason: "uncommitted_work"}, "⚠ paused", "uncommitted_work"},
		{server.WriteableCopyResponse{Status: "missing"}, "❌ missing", "path does not exist"},
		{server.WriteableCopyResponse{Status: "uncommitted", Detail: "2 files"}, "⚠ uncommitted", "2 files"},
		{server.WriteableCopyResponse{Status: "from-a-newer-server"}, "⚠ from-a-newer-server", ""},
	}
	for _, c := range cases {
		status, detail := formatWriteableCopyStatus(c.copy)
		if status != c.wantStatus || detail != c.wantDetail {
			t.Errorf("%+v: got (%q, %q)", c.copy, status, detail)
		}
	}
}
