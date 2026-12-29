package manifest

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"

	"gopkg.in/yaml.v3"
)

func ParseFile(path string) (*AgentManifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read manifest %s: %w", path, err)
	}
	return Parse(data)
}

func Parse(data []byte) (*AgentManifest, error) {
	var m AgentManifest
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("parse manifest: %w", err)
	}
	// The decoder stops after one document, so other ones would be lost.
	for {
		var extra any
		err := dec.Decode(&extra)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil || extra != nil {
			return nil, fmt.Errorf("parse manifest: more than one manifest in one file")
		}
	}
	if err := Validate(m); err != nil {
		return nil, err
	}
	return &m, nil
}

func Validate(m AgentManifest) error {
	if m.Metadata.Name == "" {
		return fmt.Errorf("metadata.name is required")
	}
	if m.Spec.Base.Image == "" {
		return fmt.Errorf("spec.base.image is required")
	}
	if m.Spec.Prompt.Source != nil {
		return fmt.Errorf("spec.prompt.source is not supported, use spec.prompt.text")
	}
	if m.Spec.Prompt.Text == "" {
		return fmt.Errorf("spec.prompt.text is required")
	}
	return errors.Join(validateMCPServers(m.Spec.MCPServers), validateEnv(m.Spec.Env, m.Spec.Secrets),
		validateIdentity(m.Spec.Identity, m.Spec.MCPServers))
}

func validateMCPServers(servers []MCPServer) error {
	seen := make(map[string]bool, len(servers))
	for i, s := range servers {
		if s.Name == "" {
			return fmt.Errorf("spec.mcpServers[%d]: name is required", i)
		}
		if seen[s.Name] {
			return fmt.Errorf("duplicate MCP server %q", s.Name)
		}
		seen[s.Name] = true
		switch s.Transport {
		case "streamable_http":
			if s.URL == "" {
				return fmt.Errorf("MCP server %q: url is required for streamable_http", s.Name)
			}
			// Don't show the URL or the parse error: they may hold a password.
			u, err := url.Parse(s.URL)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return fmt.Errorf("MCP server %q: url must be an absolute http or https URL", s.Name)
			}
			if u.User != nil {
				return fmt.Errorf("MCP server %q: url must not contain credentials", s.Name)
			}
		case "stdio":
			if s.Command == "" {
				return fmt.Errorf("MCP server %q: command is required for stdio", s.Name)
			}
		default:
			return fmt.Errorf("MCP server %q: unsupported transport %q (use streamable_http or stdio)",
				s.Name, s.Transport)
		}
	}
	return nil
}
