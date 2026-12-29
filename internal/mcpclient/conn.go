package mcpclient

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const reconnectTimeout = 30 * time.Second

type serverConn struct {
	name  string
	tools []*mcpTool
	// newTransport opens a new session after the old one ended. If it is nil,
	// an ended session stays ended.
	newTransport func() (mcp.Transport, error)

	mu      sync.Mutex
	session *mcp.ClientSession
	ended   bool
}

func (c *serverConn) markEnded(session *mcp.ClientSession) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.session == session { // not an older one
		c.ended = true
	}
}

func (c *serverConn) connect(ctx context.Context, transport mcp.Transport) error {
	// MCP protocol implementation version, not the agent version
	client := mcp.NewClient(&mcp.Implementation{Name: "tarvik", Version: "v0.1.0"}, nil)
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		return fmt.Errorf("MCP server %q: failed to connect: %w", c.name, err)
	}
	c.session, c.ended = session, false
	go func() {
		_ = session.Wait()
		c.markEnded(session)
	}()
	return nil
}

// open returns the session, or a new one if it has ended. The MCP library ends
// a session for example after a 401 or 403.
func (c *serverConn) open(ctx context.Context) (*mcp.ClientSession, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.newTransport == nil || !c.ended {
		return c.session, nil
	}

	transport, err := c.newTransport()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, reconnectTimeout)
	defer cancel()
	if err := c.connect(ctx, transport); err != nil {
		return nil, err
	}
	slog.Info("connected to MCP server again", "name", c.name)
	return c.session, nil
}

// callTool never repeats a call: the server may have run it already.
func (c *serverConn) callTool(ctx context.Context, params *mcp.CallToolParams) (*mcp.CallToolResult, error) {
	session, err := c.open(ctx)
	if err != nil {
		return nil, err
	}
	result, err := session.CallTool(ctx, params)
	if errors.Is(err, mcp.ErrConnectionClosed) {
		// Don't wait for the goroutine of connect to see it.
		c.markEnded(session)
	}
	return result, err
}

func (c *serverConn) close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.session.Close()
}
