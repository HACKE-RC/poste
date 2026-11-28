package ui

import (
	"os"
	"testing"
)

// TestMain keeps the tests off the user's own config and cache: a saved
// preference, such as a dragged list width, would change every layout.
// A test that sets these itself still gets its own folder.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "poste-ui-test-")
	if err != nil {
		panic(err)
	}
	os.Setenv("XDG_CONFIG_HOME", dir+"/config")
	os.Setenv("XDG_CACHE_HOME", dir+"/cache")
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
