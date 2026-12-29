package cmd

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/redhat-et/tarvik/internal/mcpclient"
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

	m.Spec.Runtime.SkillsDir = "/skills"
	m.Spec.MCPServers = []manifest.MCPServer{
		{Name: "ledger", Transport: "streamable_http", URL: "http://ledger-mcp:8000/mcp"},
		{Name: "files", Transport: "stdio", Command: "files-mcp", Args: []string{"--root", "/workspace"},
			Env: map[string]string{"MODE": "ro"}},
	}

	cfg := readBack(t, m)
	want := []mcpclient.MCPServerConfig{
		{Name: "ledger", Transport: "streamable_http", URL: "http://ledger-mcp:8000/mcp"},
		{Name: "files", Transport: "stdio", Command: "files-mcp", Args: []string{"--root", "/workspace"},
			Env: map[string]string{"MODE": "ro"}},
	}
	if !reflect.DeepEqual(cfg.Tools.MCP, want) {
		t.Errorf("tools.mcp = %+v, want %+v", cfg.Tools.MCP, want)
	}
	if cfg.SkillsDir != "/skills" {
		t.Errorf("skills_dir lost: %q", cfg.SkillsDir)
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

func TestGeneratedAgentConfigSpecialCharacters(t *testing.T) {
	m := &manifest.AgentManifest{}
	m.Spec.Runtime.Tools.WebFetch.AllowedHosts = []string{"*.example.com"}
	m.Spec.MCPServers = []manifest.MCPServer{
		{Name: "x", Transport: "stdio", Command: "x", Args: []string{"a: b # c"}}}

	cfg := readBack(t, m)
	if h := cfg.Tools.WebFetch.AllowedHosts; len(h) != 1 || h[0] != "*.example.com" {
		t.Errorf("allowed_hosts = %v", h)
	}
	if a := cfg.Tools.MCP[0].Args; len(a) != 1 || a[0] != "a: b # c" {
		t.Errorf("args = %v", a)
	}
}

// readBack generates agent-config.yaml and loads it as the runtime does.
func readBack(t *testing.T, m *manifest.AgentManifest) *AgentConfig {
	t.Helper()
	content, err := manifest.BuildAgentConfigYAML(m)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "agent-config.yaml"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadAgentConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}
