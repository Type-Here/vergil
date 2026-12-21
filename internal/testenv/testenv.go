// Package testenv isolates tests from the user's own configuration.
package testenv

import "testing"

// Home points every variable that os.UserConfigDir and os.UserHomeDir read
// (Linux, macOS, Windows) at a new folder, and returns it.
func Home(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	for _, k := range []string{"XDG_CONFIG_HOME", "HOME", "AppData", "USERPROFILE"} {
		t.Setenv(k, home)
	}
	return home
}
