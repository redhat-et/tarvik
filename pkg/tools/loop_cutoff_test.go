package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/redhat-et/tarvik/pkg/llm"
)

// recordingProvider keeps the messages of the last call.
type recordingProvider struct {
	mockProvider
	last []llm.Message
}

func (p *recordingProvider) CompleteWithTools(ctx context.Context,
	msgs []llm.Message, defs []llm.ToolDefinition) (*llm.Response, error) {
	p.last = msgs
	return p.mockProvider.CompleteWithTools(ctx, msgs, defs)
}

type countingTool struct{ runs int }

func (c *countingTool) Name() string               { return "write_file" }
func (c *countingTool) Description() string        { return "" }
func (c *countingTool) Parameters() map[string]any { return map[string]any{} }
func (c *countingTool) Execute(context.Context, map[string]any) *ToolResult {
	c.runs++
	return OK("written")
}

func cut(text string) *llm.Response {
	return &llm.Response{StopReason: llm.StopReasonMaxTokens, Content: text}
}

func runLoop(p llm.Provider, r *Registry) (string, error) {
	return RunToolLoop(context.Background(), p,
		[]llm.Message{{Role: "user", Content: "go"}}, r, DefaultLoopConfig())
}

func TestCutOffTextIsContinued(t *testing.T) {
	p := &recordingProvider{mockProvider: mockProvider{responses: []*llm.Response{
		cut("one, "), cut("two, "),
		{StopReason: llm.StopReasonEndTurn, Content: "three"},
	}}}
	got, err := runLoop(p, NewRegistry(nil))
	if err != nil || got != "one, two, three" {
		t.Fatalf("got %q, %v", got, err)
	}
	if last := p.last[len(p.last)-1]; last.Role != "user" || last.Content != continueText {
		t.Errorf("last message = %+v", last)
	}
}

func TestToolCallInsideContinuedAnswer(t *testing.T) {
	call := []llm.ToolCall{{ID: "1", Name: "write_file", Args: map[string]any{}}}
	for name, tc := range map[string]struct {
		responses []*llm.Response
		want      string
	}{
		"after a cutoff": {[]*llm.Response{
			cut("one, "),
			{StopReason: llm.StopReasonToolUse, Content: "two, ", ToolCalls: call},
			{StopReason: llm.StopReasonEndTurn, Content: "three"},
		}, "one, two, three"},
		"without a cutoff": {[]*llm.Response{
			{StopReason: llm.StopReasonToolUse, Content: "Let me check.", ToolCalls: call},
			{StopReason: llm.StopReasonEndTurn, Content: "answer"},
		}, "answer"},
	} {
		r := NewRegistry([]string{"write_file"})
		r.Register(&countingTool{})
		got, err := runLoop(&mockProvider{responses: tc.responses}, r)
		if err != nil || got != tc.want {
			t.Errorf("%s: got %q, %v; want %q", name, got, err, tc.want)
		}
	}
}

func TestRepeatedCutOffFails(t *testing.T) {
	p := &recordingProvider{mockProvider: mockProvider{responses: []*llm.Response{
		cut(""), cut(""), cut(""), cut(""),
	}}}
	_, err := runLoop(p, NewRegistry(nil))
	if err == nil || !strings.Contains(err.Error(), "--llm-max-tokens") {
		t.Fatalf("error = %v", err)
	}
	if p.callIdx != maxCutOffResponses {
		t.Errorf("%d calls, want %d", p.callIdx, maxCutOffResponses)
	}
	for _, m := range p.last {
		if m.Role == "assistant" {
			t.Error("an empty assistant message was sent; some APIs reject it")
		}
	}
}

func TestToolCallWithInvalidArgsIsNotRun(t *testing.T) {
	tool := &countingTool{}
	r := NewRegistry([]string{"write_file"})
	r.Register(tool)
	p := &recordingProvider{mockProvider: mockProvider{responses: []*llm.Response{
		{StopReason: llm.StopReasonMaxTokens, ToolCalls: []llm.ToolCall{
			{ID: "good", Name: "write_file", Args: map[string]any{}},
			{ID: "bad", Name: "write_file", Args: map[string]any{}, ArgsError: "unexpected end of JSON input"},
		}},
		{StopReason: llm.StopReasonEndTurn, Content: "done"},
	}}}
	got, err := runLoop(p, r)
	if err != nil || got != "done" {
		t.Fatalf("got %q, %v", got, err)
	}
	if tool.runs != 1 {
		t.Errorf("tool ran %d times, want 1", tool.runs)
	}
	res := p.last[len(p.last)-1].ToolResults
	if len(res) != 2 || res[0].IsError || !res[1].IsError ||
		!strings.Contains(res[1].Output, "was not run") {
		t.Errorf("tool results = %+v", res)
	}
}
