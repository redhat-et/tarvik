package mcpclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/redhat-et/tarvik/internal/svid"
)

func testIdentity() *svid.Source {
	return svid.NewSource("aud", func(context.Context, string) (string, time.Time, error) {
		return "my-svid", time.Now().Add(time.Hour), nil
	})
}

func TestValidateConfig_Auth(t *testing.T) {
	tests := []struct {
		transport, auth string
		ok              bool
	}{
		{"streamable_http", "", true},
		{"streamable_http", "spiffe", true},
		{"streamable_http", "basic", false},
		{"stdio", "spiffe", false},
	}
	for _, tt := range tests {
		c := MCPServerConfig{Name: "x", Transport: tt.transport, URL: "http://x/mcp", Command: "x", Auth: tt.auth}
		if err := c.validate(); (err == nil) != tt.ok {
			t.Errorf("%s with auth %q: error = %v, want ok = %v", tt.transport, tt.auth, err, tt.ok)
		}
	}
}

func TestNewManager_SpiffeWithoutIdentity(t *testing.T) {
	_, err := NewManager(t.Context(), []MCPServerConfig{
		{Name: "ledger", Transport: "streamable_http", URL: "http://localhost:1/mcp", Auth: "spiffe"},
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "ledger") || !strings.Contains(err.Error(), "identity") {
		t.Errorf("error = %v, want one about ledger and identity", err)
	}
}

// httpServer is a real MCP server over HTTP that remembers the tokens it got.
type httpServer struct {
	url    string
	mu     sync.Mutex
	tokens []string
}

func newHTTPServer(t *testing.T, tool string) *httpServer {
	t.Helper()
	inner := newInMemoryTestServer(t, "test", tool).server
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return inner }, nil)
	s := &httpServer{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.tokens = append(s.tokens, r.Header.Get(svid.Header))
		s.mu.Unlock()
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	s.url = srv.URL + "/mcp"
	return s
}

func TestNewManager_TokenOnlyForMarkedServer(t *testing.T) {
	marked, plain := newHTTPServer(t, "read"), newHTTPServer(t, "read")
	mgr, err := NewManager(t.Context(), []MCPServerConfig{
		{Name: "marked", Transport: "streamable_http", URL: marked.url, Auth: "spiffe"},
		{Name: "plain", Transport: "streamable_http", URL: plain.url},
	}, testIdentity())
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range mgr.Tools() {
		if res := tool.Execute(t.Context(), map[string]any{}); res.Error {
			t.Fatalf("%s: %+v", tool.Name(), res)
		}
	}
	_ = mgr.Close()

	for _, tt := range []struct {
		name   string
		server *httpServer
		want   string
	}{{"marked", marked, "my-svid"}, {"plain", plain, ""}} {
		tt.server.mu.Lock()
		if len(tt.server.tokens) < 3 {
			t.Errorf("%s: only %d requests", tt.name, len(tt.server.tokens))
		}
		for i, got := range tt.server.tokens {
			if got != tt.want {
				t.Errorf("%s: request %d has token %q, want %q", tt.name, i, got, tt.want)
			}
		}
		tt.server.mu.Unlock()
	}
}
