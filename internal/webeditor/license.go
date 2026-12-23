package webeditor

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// The terms the CLI itself names when it starts. Without a terminal it prints
// them and carries on, so the question has to be asked here.
const (
	LicenseURL = "https://aka.ms/vscode-server-license"
	PrivacyURL = "https://privacy.microsoft.com/en-US/privacystatement"
)

type licenseState struct {
	Accepted bool `json:"accepted"`
}

// licenseStatePath sits beside the onboarding record: like it, the answer
// belongs to the person at this workstation, not to a VM or a profile.
func licenseStatePath() string {
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		if home, err := os.UserHomeDir(); err == nil {
			base = filepath.Join(home, ".local", "state")
		} else {
			base = os.TempDir()
		}
	}
	return filepath.Join(base, "sandbar", "vscode-license.json")
}

// LicenseAccepted reports whether the user of this workstation has accepted
// Microsoft's VS Code Server terms. An unreadable record is an error, and
// never counts as a yes.
func LicenseAccepted() (bool, error) {
	data, err := os.ReadFile(licenseStatePath())
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read VS Code license answer: %w", err)
	}
	var state licenseState
	if err := json.Unmarshal(data, &state); err != nil {
		return false, fmt.Errorf("read VS Code license answer: %w", err)
	}
	return state.Accepted, nil
}

// SaveLicenseAccepted records a yes. A no is not stored, so the question is
// asked again next time.
func SaveLicenseAccepted() error {
	if err := writeLicenseState(licenseStatePath()); err != nil {
		return fmt.Errorf("save VS Code license answer: %w", err)
	}
	return nil
}

func writeLicenseState(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// CreateTemp makes the file 0600.
	tmp, err := os.CreateTemp(filepath.Dir(path), ".vscode-license-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if err := json.NewEncoder(tmp).Encode(licenseState{Accepted: true}); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
