package launchd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNewManager(t *testing.T) {
	t.Helper()

	m := NewManager()
	if m == nil {
		t.Fatal("NewManager returned nil")
	}
	if m.timeout == 0 {
		t.Error("Manager timeout not set")
	}
}

func TestGetPlistPathForLabel(t *testing.T) {
	defaultPrefix := "agenc-cron."
	tests := []struct {
		name         string
		label        string
		wantFilename string
	}{
		{
			name:         "current format with UUID",
			label:        "agenc-cron.a1b2c3d4-e5f6-7890-abcd-ef1234567890",
			wantFilename: "agenc-cron.a1b2c3d4-e5f6-7890-abcd-ef1234567890.plist",
		},
		{
			name:         "legacy format with name",
			label:        "agenc-cron-my-cron-job",
			wantFilename: "agenc-cron.my-cron-job.plist",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path, err := GetPlistPathForLabel(defaultPrefix, tt.label)
			if err != nil {
				t.Fatalf("GetPlistPathForLabel() error = %v", err)
			}
			if filepath.Base(path) != tt.wantFilename {
				t.Errorf("GetPlistPathForLabel() filename = %v, want %v", filepath.Base(path), tt.wantFilename)
			}
		})
	}
}

func TestVerifyLaunchctlAvailable(t *testing.T) {
	// This test will only pass on macOS where launchctl is available
	// Skip on other platforms
	err := VerifyLaunchctlAvailable()
	if err != nil {
		t.Skipf("launchctl not available (expected on macOS only): %v", err)
	}
}

func TestRemoveJobByLabel_AbsentJobIsNotAnError(t *testing.T) {
	if err := VerifyLaunchctlAvailable(); err != nil {
		t.Skipf("launchctl not available (expected on macOS only): %v", err)
	}

	if err := NewManager().RemoveJobByLabel("agenc-test.no-such-job"); err != nil {
		t.Errorf("removing a job launchd does not have should succeed: %v", err)
	}
}

// Shell functions for fakeLaunchctl scripts. The messages and exit codes are the
// real launchctl's (macOS 27): a refused load or unload still exits 0.
const fakeLaunchctlHelpers = `#!/bin/sh
state=$(dirname "$0")
refuse_load() { echo "Load failed: 5: Input/output error"; exit 0; }
refuse_unload() { echo "Unload failed: 5: Input/output error"; exit 0; }
listed() { exit 0; }
not_listed() { echo "Could not find service \"$1\" in domain for port"; exit 113; }
echo "$*" >> "$state/calls"
`

// fakeLaunchctl puts a launchctl on PATH that runs the given `case "$1"` arms,
// and returns the directory it lives in, which the script knows as $state.
func fakeLaunchctl(t *testing.T, caseArms string) string {
	t.Helper()
	dirpath := t.TempDir()
	script := fakeLaunchctlHelpers + "case \"$1\" in\n" + caseArms + "\nesac\n"
	if err := os.WriteFile(filepath.Join(dirpath, "launchctl"), []byte(script), 0755); err != nil {
		t.Fatalf("failed to write fake launchctl: %v", err)
	}
	t.Setenv("PATH", dirpath+":/usr/bin:/bin")
	return dirpath
}

func fakeLaunchctlCalls(t *testing.T, dirpath string) string {
	t.Helper()
	calls, err := os.ReadFile(filepath.Join(dirpath, "calls"))
	if err != nil {
		t.Fatalf("failed to read fake launchctl calls: %v", err)
	}
	return string(calls)
}

func TestLoadPlist(t *testing.T) {
	tests := []struct {
		name     string
		caseArms string
		wantErr  bool
	}{
		{"accepted", `load) ;; list) listed ;;`, false},
		{"refused", `load) refuse_load ;; list) not_listed "$2" ;;`, true},
		// What a load gets while an earlier job with the label is still exiting.
		{"refused while an old job holds the label", `load) refuse_load ;; list) listed ;;`, true},
		{"nothing printed but not loaded", `load) ;; list) not_listed "$2" ;;`, true},
		{"result cannot be checked", `load) ;; list) echo "some other failure"; exit 1 ;;`, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dirpath := fakeLaunchctl(t, tt.caseArms)
			err := NewManager().LoadPlist("/some/dir/agenc-cron.some-id.plist")
			if (err != nil) != tt.wantErr {
				t.Errorf("LoadPlist() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !strings.Contains(fakeLaunchctlCalls(t, dirpath), "load /some/dir/agenc-cron.some-id.plist\n") {
				t.Error("launchctl load was not called with the plist path")
			}
		})
	}
}

func TestUnloadPlist(t *testing.T) {
	tests := []struct {
		name     string
		caseArms string
		wantErr  bool
	}{
		{"accepted", `unload) ;; list) not_listed "$2" ;;`, false},
		{"job was not loaded", `unload) refuse_unload ;; list) not_listed "$2" ;;`, false},
		{"refused and still loaded", `unload) refuse_unload ;; list) listed ;;`, true},
		{"nothing printed but never goes", `unload) ;; list) listed ;;`, true},
		{"still stopping, then gone", `unload) ;;
list) if [ -e "$state/polled" ]; then not_listed "$2"; fi; touch "$state/polled"; listed ;;`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dirpath := fakeLaunchctl(t, tt.caseArms)
			m := NewManager()
			m.timeout = 2 * time.Second
			err := m.UnloadPlist("/some/dir/agenc-cron.some-id.plist")
			if (err != nil) != tt.wantErr {
				t.Errorf("UnloadPlist() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !strings.Contains(fakeLaunchctlCalls(t, dirpath), "list agenc-cron.some-id\n") {
				t.Error("the job's label was not looked up in launchd")
			}
		})
	}
}

func TestRemovePlist(t *testing.T) {
	tests := []struct {
		name         string
		caseArms     string
		wantErr      bool
		wantFileKept bool
	}{
		{"job was not loaded", `unload) refuse_unload ;; list) not_listed "$2" ;; remove) exit 1 ;;`, false, false},
		{"unload refused, removed by label", `unload) refuse_unload ;; list) listed ;; remove) ;;`, false, false},
		{"unload and remove both fail", `unload) refuse_unload ;; list) listed ;; remove) exit 1 ;;`, true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fakeLaunchctl(t, tt.caseArms)
			plistPath := filepath.Join(t.TempDir(), "agenc-cron.some-id.plist")
			if err := os.WriteFile(plistPath, []byte("test"), 0644); err != nil {
				t.Fatalf("failed to create test plist: %v", err)
			}
			err := NewManager().RemovePlist(plistPath)
			if (err != nil) != tt.wantErr {
				t.Errorf("RemovePlist() error = %v, wantErr %v", err, tt.wantErr)
			}
			if _, statErr := os.Stat(plistPath); (statErr == nil) != tt.wantFileKept {
				t.Errorf("plist file kept = %v, want %v", statErr == nil, tt.wantFileKept)
			}
		})
	}
}

// Runs the real launchctl, so that a change in what it prints or returns is
// noticed. The plist does not exist, so launchd is left as it was.
func TestLoadAndUnloadPlist_RealLaunchctl(t *testing.T) {
	if err := VerifyLaunchctlAvailable(); err != nil {
		t.Skipf("launchctl not available (expected on macOS only): %v", err)
	}

	plistPath := filepath.Join(t.TempDir(), "agenc-test.no-such-job.plist")
	if err := NewManager().LoadPlist(plistPath); err == nil {
		t.Error("loading a plist launchd refuses should be an error")
	}
	if err := NewManager().UnloadPlist(plistPath); err != nil {
		t.Errorf("unloading a job launchd does not have should succeed: %v", err)
	}
}
