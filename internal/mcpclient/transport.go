package mcpclient

import (
	"fmt"
	"os/exec"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/redhat-et/tarvik/internal/egress"
	"github.com/redhat-et/tarvik/internal/svid"
)

// authSPIFFE sends the agent's SPIFFE token with each request.
const authSPIFFE = "spiffe"

// MCPServerConfig defines an MCP server connection in agent-config.yaml.
type MCPServerConfig struct {
	Name      string            `yaml:"name"`
	Transport string            `yaml:"transport"`
	URL       string            `yaml:"url"`
	Command   string            `yaml:"command"`
	Args      []string          `yaml:"args"`
	Env       map[string]string `yaml:"env"`
	// Auth is empty or "spiffe".
	Auth string `yaml:"auth"`
}

func (c *MCPServerConfig) validate() error {
	if c.Name == "" {
		return fmt.Errorf("MCP server: name is required")
	}
	switch c.Transport {
	case "streamable_http":
		if c.URL == "" {
			return fmt.Errorf("MCP server %q: url is required for streamable_http transport", c.Name)
		}
	case "stdio":
		if c.Command == "" {
			return fmt.Errorf("MCP server %q: command is required for stdio transport", c.Name)
		}
	default:
		return fmt.Errorf("MCP server %q: unsupported transport %q (must be \"streamable_http\" or \"stdio\")", c.Name, c.Transport)
	}
	switch {
	case c.Auth != "" && c.Auth != authSPIFFE:
		return fmt.Errorf("MCP server %q: unsupported auth %q (must be \"spiffe\" or empty)", c.Name, c.Auth)
	case c.Auth != "" && c.Transport != "streamable_http":
		return fmt.Errorf("MCP server %q: auth works only with streamable_http transport", c.Name)
	}
	return nil
}

func (c *MCPServerConfig) newTransport(id *svid.Source) (mcp.Transport, error) {
	switch c.Transport {
	case "streamable_http":
		client := egress.NewClient(0)
		if c.Auth == authSPIFFE {
			if id == nil {
				return nil, fmt.Errorf("MCP server %q: auth spiffe needs identity.audience in agent-config.yaml", c.Name)
			}
			var err error
			if client, err = id.Client(client, c.URL); err != nil {
				return nil, fmt.Errorf("MCP server %q: %w", c.Name, err)
			}
		}
		return &mcp.StreamableClientTransport{Endpoint: c.URL, HTTPClient: client}, nil
	case "stdio":
		cmd := exec.Command(c.Command, c.Args...)
		if len(c.Env) > 0 {
			cmd.Env = append(cmd.Environ(), envSlice(c.Env)...)
		}
		return &mcp.CommandTransport{
			Command: cmd,
		}, nil
	default:
		panic("unreachable: validate() should be called before newTransport()")
	}
}

func envSlice(env map[string]string) []string {
	s := make([]string, 0, len(env))
	for k, v := range env {
		s = append(s, k+"="+v)
	}
	return s
}
