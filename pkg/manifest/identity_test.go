package manifest

import (
	"strings"
	"testing"
)

func TestValidateIdentity(t *testing.T) {
	const http = "\n  mcpServers: [{name: ledger, transport: streamable_http, url: 'http://ledger:8000/mcp', auth: spiffe}]\n"
	tests := []struct{ name, spec, want string }{
		{"valid", "  identity: {user: anna, capabilities: [finance, hr-read]}" + http, ""},
		{"email as user", "  identity: {user: anna@example.com, capabilities: [finance]}\n", ""},
		{"no user", "  identity: {capabilities: [finance]}\n", "spec.identity.user"},
		{"no capabilities", "  identity: {user: anna}\n", "spec.identity.capabilities"},
		{"duplicate", "  identity: {user: anna, capabilities: [finance, finance]}\n", "duplicate"},
		{"two scopes in one", "  identity: {user: anna, capabilities: ['finance hr']}\n", "finance hr"},
		{"bad user", "  identity: {user: \"anna\\nx\", capabilities: [finance]}\n", "spec.identity.user"},
		{"auth without identity", http, "spec.identity"},
		{"auth with stdio", "  identity: {user: anna, capabilities: [finance]}\n" +
			"  mcpServers: [{name: files, transport: stdio, command: files-mcp, auth: spiffe}]\n", "files"},
		{"unknown auth", "  mcpServers: [{name: ledger, transport: streamable_http, url: 'http://l/mcp', auth: basic}]\n", "basic"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(minimal + tt.spec))
			if tt.want == "" && err != nil {
				t.Fatal(err)
			}
			if tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestGenerateK8s_IdentityNotSupported(t *testing.T) {
	m := source(t, "finance-anna", withIdentity("finance")).Manifest
	_, err := GenerateK8s(m, nil)
	if err == nil || err.Error() != "spec.identity is only supported with --target quadlet" {
		t.Errorf("error = %v", err)
	}
}
