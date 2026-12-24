package llm

// StopReason indicates why the LLM stopped generating.
type StopReason string

const (
	StopReasonEndTurn StopReason = "end_turn"
	StopReasonToolUse StopReason = "tool_use"
	// StopReasonMaxTokens means the response was cut off at the output limit.
	StopReasonMaxTokens StopReason = "max_tokens"
)

// ToolDefinition describes a tool available to the LLM.
type ToolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// ToolCall represents the LLM's request to invoke a tool.
type ToolCall struct {
	ID   string         `json:"id"`
	Name string         `json:"name"`
	Args map[string]any `json:"args"`
	// ArgsError is set when the arguments were not complete, valid JSON,
	// usually because the response was cut off. Such a call must not run.
	ArgsError string `json:"args_error,omitempty"`
}

// ToolResultContent carries the result of a tool execution
// back to the LLM.
type ToolResultContent struct {
	ToolUseID string `json:"tool_use_id"`
	Output    string `json:"output"`
	IsError   bool   `json:"is_error,omitempty"`
}

// Message represents a conversation message for multi-turn
// tool-use interactions.
type Message struct {
	Role        string              // "user", "assistant", "tool"
	Content     string              // text content (for user/assistant)
	ToolCalls   []ToolCall          // tool calls (assistant only)
	ToolResults []ToolResultContent // tool results (tool role only)
	Reasoning   Reasoning           // reasoning behind the message (assistant only)
}

// Reasoning is the model's thinking before an answer or a tool call. It is not
// part of the answer. Sending it back with the next request of the same task
// keeps a reasoning model from working out the same things again.
type Reasoning struct {
	Field string // name of the API field that carried the text
	Text  string
}

// Usage tracks token consumption from an LLM response.
type Usage struct {
	InputTokens      int `json:"input_tokens"`
	OutputTokens     int `json:"output_tokens"`
	CacheReadTokens  int `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int `json:"cache_write_tokens,omitempty"`
	TotalTokens      int `json:"total_tokens"`
}

// Response is the LLM's reply from CompleteWithTools.
type Response struct {
	StopReason StopReason
	Content    string     // text content (may be empty if only tool calls)
	ToolCalls  []ToolCall // tool calls (empty if end_turn)
	Reasoning  Reasoning  // empty if the server reports none
	Usage      Usage
}

// HasToolCalls returns true if the response contains tool call
// requests.
func (r *Response) HasToolCalls() bool {
	return len(r.ToolCalls) > 0
}

// StreamEventType identifies the kind of streaming event.
type StreamEventType string

const (
	StreamEventTextDelta StreamEventType = "text_delta"
	StreamEventDone      StreamEventType = "done"
	StreamEventError     StreamEventType = "error"
)

// StreamEvent carries a single event from a streaming LLM response.
type StreamEvent struct {
	Type    StreamEventType
	Content string // text chunk for TextDelta, error message for Error
	Usage   Usage  // populated only for Done events
}
