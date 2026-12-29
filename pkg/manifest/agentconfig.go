package manifest

import (
	"bytes"
	"fmt"

	"gopkg.in/yaml.v3"
)

// agentConfig is the part of agent-config.yaml that a manifest can set. The
// key names must match AgentConfig in internal/cmd, which reads the file.
type agentConfig struct {
	SkillsDir string           `yaml:"skills_dir,omitempty"`
	Tools     agentConfigTools `yaml:"tools,omitempty"`
	Loop      agentConfigLoop  `yaml:"loop,omitempty"`

	Identity *agentConfigIdentity `yaml:"identity,omitempty"`
}

type agentConfigIdentity struct {
	Socket   string `yaml:"socket"`
	Audience string `yaml:"audience"`
}

type agentConfigTools struct {
	Allowed  []string            `yaml:"allowed,omitempty"`
	Exec     agentConfigExec     `yaml:"exec,omitempty"`
	WebFetch agentConfigWebFetch `yaml:"web_fetch,omitempty"`
	MCP      []MCPServer         `yaml:"mcp,omitempty"`
}

type agentConfigExec struct {
	Timeout   int `yaml:"timeout,omitempty"`
	MaxOutput int `yaml:"max_output,omitempty"`
}

type agentConfigWebFetch struct {
	AllowedHosts []string `yaml:"allowed_hosts,omitempty"`
}

type agentConfigLoop struct {
	MaxIterations int `yaml:"max_iterations,omitempty"`
}

// BuildAgentConfigYAML returns the agent-config.yaml for a manifest.
func BuildAgentConfigYAML(m *AgentManifest) (string, error) {
	return buildAgentConfig(m, nil)
}

func buildAgentConfig(m *AgentManifest, id *agentConfigIdentity) (string, error) {
	r := m.Spec.Runtime
	cfg := agentConfig{
		SkillsDir: r.SkillsDir,
		Tools: agentConfigTools{
			Allowed:  r.Tools.Allowed,
			Exec:     agentConfigExec(r.Tools.Exec),
			WebFetch: agentConfigWebFetch(r.Tools.WebFetch),
			MCP:      m.Spec.MCPServers,
		},
		Loop:     agentConfigLoop(r.Loop),
		Identity: id,
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(cfg); err != nil {
		return "", fmt.Errorf("encode agent-config.yaml: %w", err)
	}
	if err := enc.Close(); err != nil {
		return "", fmt.Errorf("encode agent-config.yaml: %w", err)
	}
	return buf.String(), nil
}

func HasRuntimeConfig(m *AgentManifest) bool {
	r := m.Spec.Runtime
	return len(r.Tools.Allowed) > 0 ||
		r.Tools.Exec.Timeout > 0 ||
		r.Tools.Exec.MaxOutput > 0 ||
		len(r.Tools.WebFetch.AllowedHosts) > 0 ||
		r.Loop.MaxIterations > 0 ||
		r.SkillsDir != "" ||
		len(m.Spec.MCPServers) > 0
}
