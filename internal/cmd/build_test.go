package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Agents with tools need a built image, also for Quadlets.
func TestBuild_AgentWithIdentity(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"anna.yaml": anna(t) + "  identity: {user: anna, capabilities: [finance]}\n"})
	build := func(only string) (string, error) {
		out := filepath.Join(dir, "out"+only)
		for name, value := range map[string]string{
			"manifest": filepath.Join(dir, "anna.yaml"), "output": out, "only": only,
		} {
			if err := buildCmd.Flags().Set(name, value); err != nil {
				t.Fatal(err)
			}
		}
		return out, runBuild(buildCmd, nil)
	}
	out, err := build("")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(out, "Containerfile")); err != nil {
		t.Error(err)
	}
	if _, err := build("k8s"); err == nil || !strings.Contains(err.Error(), "spec.identity") {
		t.Errorf("error = %v, want one about spec.identity", err)
	}
}
