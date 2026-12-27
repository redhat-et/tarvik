package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redhat-et/tarvik/pkg/llm"
)

const okStream = `data: {"choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}]}

data: {"choices":[],"usage":{"prompt_tokens":7,"completion_tokens":2,"total_tokens":9}}

data: [DONE]
`

// serve starts a server that answers call n (from 1) with handler, and returns
// a provider with short retry delays and the call counter.
func serve(t *testing.T, retries int,
	handler func(n int32, w http.ResponseWriter, r *http.Request)) (*OpenAICompatProvider, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler(calls.Add(1), w, r)
	}))
	t.Cleanup(server.Close)
	p := newTestProvider(server.URL, server.Client())
	p.maxRetries = retries
	p.retryDelay = time.Millisecond
	return p, &calls
}

func ask(ctx context.Context, p *OpenAICompatProvider) (*llm.Response, error) {
	return p.CompleteWithTools(ctx, []llm.Message{{Role: "user", Content: "hi"}}, nil)
}

func TestRetriesTemporaryFailures(t *testing.T) {
	p, calls := serve(t, 5, func(n int32, w http.ResponseWriter, _ *http.Request) {
		switch n {
		case 1:
			http.Error(w, "busy", http.StatusTooManyRequests)
		case 2:
			http.Error(w, "down", http.StatusServiceUnavailable)
		case 3: // drop the connection
			panic(http.ErrAbortHandler)
		default:
			_, _ = fmt.Fprint(w, okStream)
		}
	})
	resp, err := ask(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Content != "ok" || calls.Load() != 4 {
		t.Errorf("content=%q calls=%d", resp.Content, calls.Load())
	}
}

func TestRetryLimits(t *testing.T) {
	for _, tc := range []struct {
		status, retries int
		calls           int32
	}{
		{http.StatusServiceUnavailable, 2, 3},
		{http.StatusServiceUnavailable, 0, 1},
		{http.StatusBadRequest, 5, 1},
		{http.StatusUnauthorized, 5, 1},
	} {
		p, calls := serve(t, tc.retries, func(_ int32, w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "nope", tc.status)
		})
		_, err := ask(context.Background(), p)
		if err == nil || !strings.Contains(err.Error(), fmt.Sprint(tc.status)) {
			t.Errorf("status %d: error = %v", tc.status, err)
		}
		if calls.Load() != tc.calls {
			t.Errorf("status %d, retries %d: %d calls, want %d",
				tc.status, tc.retries, calls.Load(), tc.calls)
		}
	}
}

func TestTimeoutIsNotRetried(t *testing.T) {
	p, calls := serve(t, 5, func(_ int32, _ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	})
	p.timeout = 50 * time.Millisecond
	if _, err := ask(context.Background(), p); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("error = %v, want deadline exceeded", err)
	}
	if calls.Load() != 1 {
		t.Errorf("%d calls, want 1", calls.Load())
	}
}

// stallFirst accepts the first connection but never answers on it, so the
// client's TLS handshake times out.
type stallFirst struct {
	net.Listener
	stalled net.Conn
}

func (l *stallFirst) Accept() (net.Conn, error) {
	if l.stalled == nil {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		l.stalled = conn
	}
	return l.Listener.Accept()
}

func TestHandshakeTimeoutIsRetried(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(
		func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			_, _ = io.WriteString(w, okStream)
		}))
	stall := &stallFirst{Listener: srv.Listener}
	srv.Listener = stall
	srv.StartTLS()
	t.Cleanup(func() {
		srv.Close()
		if stall.stalled != nil {
			_ = stall.stalled.Close()
		}
	})

	client := srv.Client()
	client.Transport.(*http.Transport).TLSHandshakeTimeout = 100 * time.Millisecond
	p := newTestProvider(srv.URL, client)
	p.maxRetries = 1
	p.retryDelay = time.Millisecond
	if _, err := ask(context.Background(), p); err != nil {
		t.Errorf("error = %v, want a retry after the handshake timeout", err)
	}
	if calls.Load() != 1 {
		t.Errorf("the server got %d requests, want 1", calls.Load())
	}
}

func TestStalledErrorBodyIsNotRetried(t *testing.T) {
	p, calls := serve(t, 5, func(_ int32, w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	})
	p.timeout = 50 * time.Millisecond
	_, completeErr := p.Complete(context.Background(), "system", "hi")
	_, streamErr := ask(context.Background(), p)
	for name, err := range map[string]error{"Complete": completeErr, "StreamWithTools": streamErr} {
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s: error = %v, want deadline exceeded", name, err)
		}
	}
	if calls.Load() != 2 {
		t.Errorf("%d calls, want one from each method", calls.Load())
	}
}

func TestCancelStopsWaiting(t *testing.T) {
	p, _ := serve(t, 5, func(_ int32, w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "60")
		http.Error(w, "busy", http.StatusTooManyRequests)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := ask(ctx, p); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("error = %v, want deadline exceeded", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("returned after %s", d)
	}
}

func TestBackoff(t *testing.T) {
	for attempt, full := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second} {
		for range 100 {
			if d := backoff(time.Second, attempt); d < full/2 || d > full {
				t.Fatalf("attempt %d: %s", attempt, d)
			}
		}
	}
	if d := backoff(time.Second, 1000); d > maxRetryDelay {
		t.Errorf("not capped: %s", d)
	}
}

func TestRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	for value, want := range map[string]time.Duration{
		"3":                             3 * time.Second,
		"99999999999":                   maxRetryAfter,
		"-5":                            0,
		"Wed, 23 Dec 2026 10:00:10 GMT": 10 * time.Second,
	} {
		if got, ok := retryAfter(value, now); !ok || got != want {
			t.Errorf("%q: %s, %v; want %s", value, got, ok, want)
		}
	}
	for _, value := range []string{"", "soon"} {
		if _, ok := retryAfter(value, now); ok {
			t.Errorf("%q: accepted", value)
		}
	}
}

func TestStreamRequestsUsage(t *testing.T) {
	p, _ := serve(t, 0, func(_ int32, w http.ResponseWriter, r *http.Request) {
		var body struct {
			StreamOptions struct {
				IncludeUsage bool `json:"include_usage"`
			} `json:"stream_options"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if !body.StreamOptions.IncludeUsage {
			t.Error("stream_options.include_usage not set")
		}
		_, _ = fmt.Fprint(w, okStream)
	})
	resp, err := ask(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	if want := (llm.Usage{InputTokens: 7, OutputTokens: 2, TotalTokens: 9}); resp.Usage != want {
		t.Errorf("usage = %+v, want %+v", resp.Usage, want)
	}
}

func TestToolCallArguments(t *testing.T) {
	big := strings.Repeat("x", 200<<10) // longer than the scanner's default line
	for name, tc := range map[string]struct {
		args, finish string
		wantErr      bool
		wantLen      int
		wantStop     llm.StopReason
	}{
		"complete":            {`{"content":"abc"}`, "tool_calls", false, 3, llm.StopReasonToolUse},
		"large":               {`{"content":"` + big + `"}`, "tool_calls", false, len(big), llm.StopReasonToolUse},
		"none":                {``, "tool_calls", false, 0, llm.StopReasonToolUse},
		"cut off":             {`{"content":"ab`, "length", true, 0, llm.StopReasonMaxTokens},
		"cut off before args": {``, "length", true, 0, llm.StopReasonMaxTokens},
		"complete at limit":   {`{"content":"abc"}`, "length", false, 3, llm.StopReasonMaxTokens},
	} {
		p, _ := serve(t, 0, func(_ int32, w http.ResponseWriter, _ *http.Request) {
			args, _ := json.Marshal(tc.args)
			_, _ = fmt.Fprintf(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c1",`+
				`"function":{"name":"write_file","arguments":%s}}]},"finish_reason":%q}]}`+
				"\n\ndata: [DONE]\n", args, tc.finish)
		})
		resp, err := ask(context.Background(), p)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		call := resp.ToolCalls[0]
		content, _ := call.Args["content"].(string)
		if (call.ArgsError != "") != tc.wantErr || len(content) != tc.wantLen || resp.StopReason != tc.wantStop {
			t.Errorf("%s: argsError=%q len=%d stop=%s", name, call.ArgsError, len(content), resp.StopReason)
		}
	}
}
