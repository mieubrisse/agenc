package cmd

import (
	"strings"
	"testing"

	"github.com/odyssey/agenc/internal/rex"
	"github.com/odyssey/agenc/internal/server"
)

// A mission left in the pool must reach the person who pressed the key as an
// error, the only text a Rex action shows.
func TestRexCreateMissionReportsAMissionNotShown(t *testing.T) {
	create := func(server.CreateMissionRequest) (*server.MissionResponse, error) {
		return &server.MissionResponse{ShortID: "abcd1234", NotShown: true}, nil
	}
	loc, err := rexCreateMission(create, rex.CreateSpec{}, "block:abc")
	if err == nil || !strings.Contains(err.Error(), "abcd1234") || !strings.Contains(err.Error(), "Attach Mission") {
		t.Errorf("err = %v, want one naming the mission and Attach Mission", err)
	}
	if loc != (rexMissionLocation{}) {
		t.Errorf("location = %+v, want none", loc)
	}
}
