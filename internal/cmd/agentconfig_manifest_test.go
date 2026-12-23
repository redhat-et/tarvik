package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/redhat-et/tarvik/pkg/manifest"
)

// The manifest generator and the runtime loader must agree on key names:
// an unknown key is ignored, which would silently drop the setting.
func TestGeneratedAgentConfigIsReadBack(t *testing.T) {
	m := &manifest.AgentManifest{}
	m.Spec.Runtime.Tools.Allowed = []string{"exec", "web_fetch"}
	m.Spec.Runtime.Tools.Exec.Timeout = 60
	m.Spec.Runtime.Tools.Exec.MaxOutput = 1234
	m.Spec.Runtime.Tools.WebFetch.AllowedHosts = []string{"go.dev"}
	m.Spec.Runtime.Loop.MaxIterations = 25

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "agent-config.yaml"),
		[]byte(manifest.BuildAgentConfigYAML(m)), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadAgentConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Tools.Exec.Timeout != 60 || cfg.Tools.Exec.MaxOutput != 1234 {
		t.Errorf("exec settings lost: %+v", cfg.Tools.Exec)
	}
	if h := cfg.Tools.WebFetch.AllowedHosts; len(h) != 1 || h[0] != "go.dev" {
		t.Errorf("web_fetch.allowed_hosts lost: %v", h)
	}
	if cfg.toLoopConfig().MaxIterations != 25 {
		t.Errorf("loop.max_iterations lost: %d", cfg.Loop.MaxIterations)
	}
}
