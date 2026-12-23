package cmd

import (
	"encoding/json"
	"io"

	"github.com/mieubrisse/stacktrace"

	"github.com/odyssey/agenc/internal/rex"
	"github.com/odyssey/agenc/internal/server"
)

// rexMissionLocation is where a new mission's window landed in Rex. The
// generated agenc.lua reads it from stdout and switches to that tab.
type rexMissionLocation struct {
	SessionID string `json:"session_id"`
	WindowID  string `json:"window_id"`
	TabIndex  int    `json:"tab_index,omitempty"`
}

// rexCreateMission creates the mission spec describes, on behalf of the caller
// in block, and returns where its window landed. The location is empty when
// the server could not say.
func rexCreateMission(create func(server.CreateMissionRequest) (*server.MissionResponse, error), spec rex.CreateSpec, block string) (rexMissionLocation, error) {
	resp, err := create(server.CreateMissionRequest{
		Repo:        spec.Repo,
		Adjutant:    spec.Adjutant,
		Prompt:      spec.Prompt,
		CallingPane: block,
	})
	if err != nil {
		return rexMissionLocation{}, stacktrace.Propagate(err, "failed to create mission")
	}
	return rexMissionLocation{SessionID: resp.TerminalSessionID, WindowID: resp.TerminalWindowID, TabIndex: resp.TerminalTabIndex}, nil
}

// writeRexMissionLocation writes loc to w as one JSON line.
func writeRexMissionLocation(w io.Writer, loc rexMissionLocation) error {
	data, err := json.Marshal(loc)
	if err != nil {
		return stacktrace.Propagate(err, "failed to encode the mission location")
	}
	if _, err := w.Write(append(data, '\n')); err != nil {
		return stacktrace.Propagate(err, "failed to write the mission location")
	}
	return nil
}
