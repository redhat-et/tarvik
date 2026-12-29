package manifest

import (
	"strings"
	"testing"
)

// minimal is a valid manifest that ends inside spec, so tests can add lines.
const minimal = `apiVersion: tarvik.io/v1alpha1
kind: AgentManifest
metadata: {name: finance-anna, version: 1.0.0}
spec:
  base: {image: ghcr.io/redhat-et/tarvik:0.23.1, toolBuilder: ""}
  prompt: {text: You help the finance team.}
`

func TestParseValid(t *testing.T) {
	m, err := ParseFile("../../testdata/manifest/nps-agent.yaml")
	if err != nil {
		t.Fatalf("ParseFile() error: %v", err)
	}
	if m.Metadata.Name != "nps-assistant" {
		t.Errorf("name = %q, want nps-assistant", m.Metadata.Name)
	}
	if m.Spec.Base.Image == "" {
		t.Error("base image is empty")
	}
	if len(m.Spec.Tools) != 3 {
		t.Errorf("tools count = %d, want 3", len(m.Spec.Tools))
	}
	if m.Spec.Prompt.Text == "" {
		t.Error("prompt text is empty")
	}
	if len(m.Spec.Skills) != 1 {
		t.Errorf("skills count = %d, want 1", len(m.Spec.Skills))
	}
	if len(m.Spec.Secrets) != 2 {
		t.Errorf("secrets count = %d, want 2", len(m.Spec.Secrets))
	}
}

func TestParseInvalid(t *testing.T) {
	_, err := ParseFile("../../testdata/manifest/bad-manifest.yaml")
	if err == nil {
		t.Fatal("expected validation error for bad manifest")
	}
}

func TestValidate_MissingName(t *testing.T) {
	m := AgentManifest{
		APIVersion: "tarvik.io/v1alpha1",
		Kind:       "AgentManifest",
		Spec: ManifestSpec{
			Base:   BaseImage{Image: "some-image"},
			Tools:  []string{"curl"},
			Prompt: PromptConfig{Text: "hello"},
		},
	}
	err := Validate(m)
	if err == nil {
		t.Fatal("expected error for missing name")
	}
}

func TestValidate_MissingBaseImage(t *testing.T) {
	m := AgentManifest{
		APIVersion: "tarvik.io/v1alpha1",
		Kind:       "AgentManifest",
		Metadata:   ManifestMeta{Name: "test"},
		Spec: ManifestSpec{
			Tools:  []string{"curl"},
			Prompt: PromptConfig{Text: "hello"},
		},
	}
	err := Validate(m)
	if err == nil {
		t.Fatal("expected error for missing base image")
	}
}

func TestValidate_MissingPrompt(t *testing.T) {
	m := AgentManifest{
		APIVersion: "tarvik.io/v1alpha1",
		Kind:       "AgentManifest",
		Metadata:   ManifestMeta{Name: "test"},
		Spec: ManifestSpec{
			Base:  BaseImage{Image: "some-image"},
			Tools: []string{"curl"},
		},
	}
	err := Validate(m)
	if err == nil {
		t.Fatal("expected error for missing prompt")
	}
}

func TestParse_NewFields(t *testing.T) {
	m, err := Parse([]byte(minimal + `
  mcpServers:
    - {name: ledger, transport: streamable_http, url: "http://ledger-mcp:8000/mcp"}
  secrets:
    - {name: LLM_API_KEY, required: true, podmanSecret: finance-llm-key}
  deploy: {hostPort: 9001}
`))
	if err != nil {
		t.Fatal(err)
	}
	if m.Spec.MCPServers[0].URL != "http://ledger-mcp:8000/mcp" ||
		m.Spec.Secrets[0].PodmanSecret != "finance-llm-key" || m.Spec.Deploy.HostPort != 9001 {
		t.Errorf("fields lost: %+v", m.Spec)
	}
}

func TestParse_Rejects(t *testing.T) {
	mcp := func(servers string) string { return minimal + "  mcpServers: [" + servers + "]\n" }
	tests := []struct {
		name, input, want string
	}{
		{"prompt source", strings.Replace(minimal, "{text: You help the finance team.}",
			"{source: {git: g, path: p, ref: r}}", 1), "spec.prompt.source is not supported"},
		{"no MCP name", mcp(`{transport: stdio, command: x}`), "name is required"},
		{"no url", mcp(`{name: ledger, transport: streamable_http}`), "url is required"},
		{"no command", mcp(`{name: ledger, transport: stdio}`), "command is required"},
		{"unknown transport", mcp(`{name: ledger, transport: sse}`), `unsupported transport "sse"`},
		{"duplicate MCP server", mcp(`{name: ledger, transport: stdio, command: x}, {name: ledger, transport: stdio, command: y}`),
			`duplicate MCP server "ledger"`},
		{"credentials in url", mcp(`{name: ledger, transport: streamable_http, url: "http://user:pass@host/mcp"}`),
			"must not contain credentials"},
		{"credentials in broken url", mcp(`{name: ledger, transport: streamable_http, url: "http://user:pass@host:x/mcp"}`),
			"must be an absolute http or https URL"},
		{"credentials without scheme", mcp(`{name: ledger, transport: streamable_http, url: "user:pass@h/mcp"}`),
			"must be an absolute http or https URL"},
		{"relative url", mcp(`{name: ledger, transport: streamable_http, url: "/mcp"}`),
			"must be an absolute http or https URL"},
		{"manifest after empty document", minimal + "---\n# comment\n---\n" + minimal, "more than one manifest"},
		{"second document", minimal + "---\n" + minimal, "more than one manifest"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.input))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
			if strings.Contains(err.Error(), "pass") {
				t.Errorf("error shows the password: %v", err)
			}
		})
	}
}

func TestParse_AcceptsEmptyDocumentAtEnd(t *testing.T) {
	if _, err := Parse([]byte("---\n" + minimal + "---\n")); err != nil {
		t.Errorf("error = %v, want none", err)
	}
}
