package database

import "testing"

func TestCreateMissionRecordsUnattended(t *testing.T) {
	for _, want := range []bool{true, false} {
		db := openTestDB(t)
		created, err := db.CreateMission("github.com/owner/repo", &CreateMissionParams{Unattended: want})
		if err != nil {
			t.Fatalf("failed to create mission: %v", err)
		}
		if created.Unattended == nil || *created.Unattended != want {
			t.Fatalf("expected created mission Unattended=%v, got %v", want, created.Unattended)
		}

		got, err := db.GetMission(created.ID)
		if err != nil {
			t.Fatalf("failed to get mission: %v", err)
		}
		if got.Unattended == nil || *got.Unattended != want {
			t.Fatalf("expected stored Unattended=%v, got %v", want, got.Unattended)
		}
		if got.IsUnattended() != want {
			t.Errorf("expected IsUnattended()=%v, got %v", want, got.IsUnattended())
		}

		listed, err := db.ListMissions(ListMissionsParams{})
		if err != nil {
			t.Fatalf("failed to list missions: %v", err)
		}
		if len(listed) != 1 || listed[0].Unattended == nil || *listed[0].Unattended != want {
			t.Errorf("expected listed mission Unattended=%v, got %+v", want, listed)
		}
	}
}

func TestIsUnattendedFallsBackToSource(t *testing.T) {
	cron, mission := "cron", "mission"
	tests := []struct {
		name   string
		source *string
		want   bool
	}{
		{"cron source", &cron, true},
		{"mission source", &mission, false},
		{"nil source", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := openTestDB(t)
			created, err := db.CreateMission("github.com/owner/repo", &CreateMissionParams{Source: tt.source})
			if err != nil {
				t.Fatalf("failed to create mission: %v", err)
			}
			if _, err := db.conn.Exec("UPDATE missions SET unattended = NULL WHERE id = ?", created.ID); err != nil {
				t.Fatalf("failed to null the column: %v", err)
			}
			got, err := db.GetMission(created.ID)
			if err != nil {
				t.Fatalf("failed to get mission: %v", err)
			}
			if got.Unattended != nil {
				t.Fatalf("expected nil Unattended for a NULL column, got %v", *got.Unattended)
			}
			if got.IsUnattended() != tt.want {
				t.Errorf("expected IsUnattended()=%v, got %v", tt.want, got.IsUnattended())
			}
		})
	}
}

func TestMigrateAddUnattendedIsIdempotent(t *testing.T) {
	db := openTestDB(t)
	for i := 0; i < 2; i++ {
		if err := migrateAddUnattended(db.conn); err != nil {
			t.Fatalf("run %d of migrateAddUnattended failed: %v", i+1, err)
		}
	}
}
