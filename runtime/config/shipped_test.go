package config

import "testing"

// TestShippedRuntimeConfig loads config/runtime.yaml the way loopd does at
// start. loopd exits when this fails, so no local job runs.
func TestShippedRuntimeConfig(t *testing.T) {
	t.Setenv("LOOPD_REPO", t.TempDir()) // docker-compose.yml sets it
	c, err := Load("../../config/runtime.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Validate(); err != nil {
		t.Error(err)
	}
}
