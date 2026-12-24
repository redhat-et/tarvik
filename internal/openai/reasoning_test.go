package openai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/redhat-et/tarvik/pkg/llm"
	"github.com/redhat-et/tarvik/pkg/tools"
)

type noopTool struct{}

func (noopTool) Name() string               { return "noop" }
func (noopTool) Description() string        { return "Do nothing." }
func (noopTool) Parameters() map[string]any { return map[string]any{"type": "object"} }
func (noopTool) Execute(context.Context, map[string]any) *tools.ToolResult {
	return tools.OK("ok")
}

// secondRequestAssistant runs the tool loop against a server that streams the
// given deltas and then a tool call. It returns the assistant message that the
// next request carries.
func secondRequestAssistant(t *testing.T, provider *OpenAICompatProvider, deltas ...string) map[string]any {
	t.Helper()
	var requests [][]byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests = append(requests, body)
		w.Header().Set("Content-Type", "text/event-stream")
		if len(requests) == 1 {
			for _, delta := range deltas {
				_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":%s}]}\n\n", delta)
			}
			_, _ = fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"noop","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`+"\n\n")
		} else {
			_, _ = fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"DONE"},"finish_reason":"stop"}]}`+"\n\n")
		}
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()
	provider.baseURL, provider.client = server.URL, server.Client()

	registry := tools.NewRegistry([]string{"noop"})
	registry.Register(noopTool{})
	answer, err := tools.RunToolLoop(context.Background(), provider,
		[]llm.Message{{Role: "user", Content: "go"}}, registry, tools.DefaultLoopConfig())
	if err != nil {
		t.Fatal(err)
	}
	if answer != "DONE" {
		t.Errorf("answer = %q, want only the visible text", answer)
	}
	if len(requests) != 2 {
		t.Fatalf("got %d requests, want 2", len(requests))
	}

	var second struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(requests[1], &second); err != nil {
		t.Fatal(err)
	}
	for _, msg := range second.Messages {
		if msg["role"] == "assistant" {
			return msg
		}
	}
	t.Fatal("no assistant message in the second request")
	return nil
}

func TestReasoningIsSentBack(t *testing.T) {
	tests := []struct {
		name   string
		deltas []string
		want   map[string]any // reasoning fields of the assistant message
	}{
		{
			name:   "reasoning_content",
			deltas: []string{`{"reasoning_content":"first "}`, `{"reasoning_content":"second"}`},
			want:   map[string]any{"reasoning_content": "first second"},
		},
		{
			name:   "reasoning",
			deltas: []string{`{"reasoning":"first "}`, `{"reasoning":"second"}`},
			want:   map[string]any{"reasoning": "first second"},
		},
		{
			name:   "both fields with the same text",
			deltas: []string{`{"reasoning":"once","reasoning_content":"once"}`},
			want:   map[string]any{"reasoning_content": "once"},
		},
		{
			name:   "no reasoning",
			deltas: []string{`{"content":"visible"}`},
			want:   map[string]any{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msg := secondRequestAssistant(t, newTestProvider("", nil), tt.deltas...)
			for _, field := range []string{"reasoning_content", "reasoning"} {
				got, sent := msg[field]
				want, expected := tt.want[field]
				if sent != expected || got != want {
					t.Errorf("%s = %v (sent: %v), want %v (sent: %v)", field, got, sent, want, expected)
				}
			}
		})
	}
}

func TestReasoningCanBeDropped(t *testing.T) {
	provider, err := NewOpenAICompatProvider(llm.Config{APIKey: "test-key", DropReasoning: true})
	if err != nil {
		t.Fatal(err)
	}
	msg := secondRequestAssistant(t, provider, `{"reasoning_content":"thinking"}`)
	if got, sent := msg["reasoning_content"]; sent {
		t.Errorf("reasoning_content = %v, want it dropped", got)
	}
}
