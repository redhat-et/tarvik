package openai

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/redhat-et/tarvik/internal/egress"
	"github.com/redhat-et/tarvik/internal/telemetry"
	"github.com/redhat-et/tarvik/pkg/llm"
)

func init() {
	llm.RegisterOpenAICompatProvider(func(cfg llm.Config) (llm.Provider, error) {
		return NewOpenAICompatProvider(cfg)
	})
}

// OpenAICompatProvider implements the Provider interface for OpenAI-compatible APIs
// including OpenAI, Azure OpenAI, LiteLLM, vLLM, and other compatible services.
type OpenAICompatProvider struct {
	baseURL      string
	apiKey       string
	model        string
	maxTokens    int
	timeout      time.Duration
	maxRetries   int
	retryDelay   time.Duration
	client       *http.Client
	providerName string
	// dropReasoning keeps the model's reasoning out of later requests.
	dropReasoning bool
}

// openAIChatRequest represents the request body for OpenAI chat completions API
type openAIChatRequest struct {
	Model       string          `json:"model"`
	Messages    []openAIMessage `json:"messages"`
	MaxTokens   int             `json:"max_tokens,omitempty"`
	Temperature float64         `json:"temperature,omitempty"`
}

// openAIMessage represents a message in the OpenAI chat format
type openAIMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// openAIUsage represents token usage from the OpenAI API.
type openAIUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// openAIChatResponse represents the response from OpenAI chat completions API
type openAIChatResponse struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	Model   string `json:"model"`
	Choices []struct {
		Index        int           `json:"index"`
		Message      openAIMessage `json:"message"`
		FinishReason string        `json:"finish_reason"`
	} `json:"choices"`
	Usage openAIUsage  `json:"usage"`
	Error *openAIError `json:"error,omitempty"`
}

// openAIError represents an error response from the OpenAI API
type openAIError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    string `json:"code"`
}

// openAIToolCall represents a tool call in the OpenAI response.
type openAIToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"` // JSON string
	} `json:"function"`
}

// openAIToolDef represents a tool definition for the OpenAI API.
type openAIToolDef struct {
	Type     string `json:"type"`
	Function struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		Parameters  map[string]any `json:"parameters"`
	} `json:"function"`
}

// openAIStreamChunk represents a single SSE chunk from the OpenAI streaming API.
type openAIStreamChunk struct {
	ID      string `json:"id"`
	Choices []struct {
		Index int `json:"index"`
		Delta struct {
			Role      string                  `json:"role,omitempty"`
			Content   string                  `json:"content,omitempty"`
			ToolCalls []openAIStreamToolDelta `json:"tool_calls,omitempty"`
			// Servers use one of these two names for the reasoning text.
			ReasoningContent string `json:"reasoning_content,omitempty"`
			Reasoning        string `json:"reasoning,omitempty"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage *openAIUsage `json:"usage,omitempty"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// openAIStreamToolDelta represents an incremental tool call delta in a streaming response.
type openAIStreamToolDelta struct {
	Index    int    `json:"index"`
	ID       string `json:"id,omitempty"`
	Type     string `json:"type,omitempty"`
	Function struct {
		Name      string `json:"name,omitempty"`
		Arguments string `json:"arguments,omitempty"`
	} `json:"function"`
}

// openAIStreamRequest is the request body for streaming chat completions.
type openAIStreamRequest struct {
	Model     string            `json:"model"`
	Messages  []json.RawMessage `json:"messages"`
	Tools     []openAIToolDef   `json:"tools,omitempty"`
	MaxTokens int               `json:"max_tokens,omitempty"`
	Stream    bool              `json:"stream"`
	// StreamOptions asks for a final usage chunk; without it most servers,
	// including OpenAI and vLLM, report no token counts for a stream.
	StreamOptions openAIStreamOptions `json:"stream_options"`
}

// openAIStreamOptions configures a streaming response.
type openAIStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

// NewOpenAICompatProvider creates a new OpenAI-compatible LLM provider
func NewOpenAICompatProvider(cfg llm.Config) (*OpenAICompatProvider, error) {
	if cfg.APIKey == "" {
		return nil, fmt.Errorf("API key is required")
	}

	if cfg.BaseURL == "" {
		if cfg.Provider == llm.ProviderLiteLLM {
			return nil, fmt.Errorf("base_url is required for LiteLLM provider")
		}
		cfg.BaseURL = llm.DefaultOpenAIBaseURL
	}

	// Ensure base URL doesn't have trailing slash
	cfg.BaseURL = strings.TrimSuffix(cfg.BaseURL, "/")

	if cfg.Model == "" {
		switch cfg.Provider {
		case llm.ProviderLiteLLM:
			cfg.Model = llm.DefaultLiteLLMModel
		default:
			cfg.Model = llm.DefaultOpenAIModel
		}
	}
	if cfg.MaxTokens == 0 {
		cfg.MaxTokens = llm.DefaultMaxTokens
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = llm.DefaultTimeout
	}

	providerName := cfg.Provider
	if providerName == "" {
		providerName = llm.ProviderOpenAI
	}

	return &OpenAICompatProvider{
		baseURL:       cfg.BaseURL,
		apiKey:        cfg.APIKey,
		model:         cfg.Model,
		maxTokens:     cfg.MaxTokens,
		timeout:       time.Duration(cfg.Timeout) * time.Second,
		maxRetries:    cfg.MaxRetries,
		retryDelay:    baseRetryDelay,
		client:        egress.NewClient(0),
		providerName:  providerName,
		dropReasoning: cfg.DropReasoning,
	}, nil
}

// Complete sends a message to the OpenAI-compatible API and returns the response
func (p *OpenAICompatProvider) Complete(ctx context.Context, systemPrompt, userPrompt string) (string, error) {
	ctx, span := otel.Tracer(telemetry.TracerName).Start(ctx, "llm.api.call",
		trace.WithAttributes(
			telemetry.AttrLLMProvider.String(p.providerName),
			telemetry.AttrLLMModel.String(p.model),
		))
	defer span.End()

	reqBody := openAIChatRequest{
		Model: p.model,
		Messages: []openAIMessage{
			{Role: "system", Content: systemPrompt},
			{Role: "user", Content: userPrompt},
		},
		MaxTokens: p.maxTokens,
	}

	jsonBody, err := json.Marshal(reqBody)
	if err != nil {
		return "", fmt.Errorf("failed to marshal request: %w", err)
	}

	resp, cancel, err := p.send(ctx, jsonBody)
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
		return "", fmt.Errorf("API request failed: %w", err)
	}
	defer cancel()
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
		return "", fmt.Errorf("failed to read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		var errResp openAIChatResponse
		if json.Unmarshal(body, &errResp) == nil && errResp.Error != nil {
			errMsg := fmt.Sprintf("API error (%d): %s", resp.StatusCode, errResp.Error.Message)
			span.SetStatus(codes.Error, errMsg)
			return "", fmt.Errorf("%s", errMsg)
		}
		errMsg := fmt.Sprintf("API returned status %d", resp.StatusCode)
		span.SetStatus(codes.Error, errMsg)
		return "", fmt.Errorf("API returned status %d: %s", resp.StatusCode, string(body))
	}

	var chatResp openAIChatResponse
	if err := json.Unmarshal(body, &chatResp); err != nil {
		span.SetStatus(codes.Error, err.Error())
		return "", fmt.Errorf("failed to parse response: %w", err)
	}

	if len(chatResp.Choices) == 0 {
		span.SetStatus(codes.Error, "empty response")
		return "", fmt.Errorf("empty response from API")
	}

	result := chatResp.Choices[0].Message.Content
	span.SetAttributes(
		telemetry.AttrLLMInputTokens.Int(chatResp.Usage.PromptTokens),
		telemetry.AttrLLMOutputTokens.Int(chatResp.Usage.CompletionTokens),
		telemetry.AttrLLMTotalTokens.Int(chatResp.Usage.TotalTokens),
	)
	telemetry.AddMessageEvent(span, "llm.response", "assistant", result)

	return result, nil
}

// CompleteWithTools sends a multi-turn conversation with tool
// definitions to the OpenAI-compatible API.
func (p *OpenAICompatProvider) CompleteWithTools(ctx context.Context,
	messages []llm.Message, tools []llm.ToolDefinition) (*llm.Response, error) {
	return p.StreamWithTools(ctx, messages, tools, nil)
}

// StreamWithTools is like CompleteWithTools but calls onEvent with
// incremental text deltas as they arrive. If onEvent is nil, events
// are silently discarded. Returns the fully accumulated Response.
func (p *OpenAICompatProvider) StreamWithTools(ctx context.Context,
	messages []llm.Message, tools []llm.ToolDefinition,
	onEvent func(llm.StreamEvent)) (*llm.Response, error) {

	ctx, span := otel.Tracer(telemetry.TracerName).Start(ctx, "llm.api.call",
		trace.WithAttributes(
			telemetry.AttrLLMProvider.String(p.providerName),
			telemetry.AttrLLMModel.String(p.model),
		))
	defer span.End()

	// Convert messages to OpenAI format
	var openaiMsgs []json.RawMessage
	for _, msg := range messages {
		var raw []byte
		var err error

		switch msg.Role {
		case "system", "user":
			raw, err = json.Marshal(map[string]string{
				"role":    msg.Role,
				"content": msg.Content,
			})
		case "assistant":
			assistantMsg := map[string]any{
				"role": "assistant",
			}
			if msg.Content != "" {
				assistantMsg["content"] = msg.Content
			}
			// Use the server's own field name, so that a server that reports
			// no reasoning never receives a field it may not know.
			if msg.Reasoning.Text != "" && !p.dropReasoning {
				assistantMsg[msg.Reasoning.Field] = msg.Reasoning.Text
			}
			if len(msg.ToolCalls) > 0 {
				var tcs []openAIToolCall
				for _, tc := range msg.ToolCalls {
					argsJSON, marshalErr := json.Marshal(tc.Args)
					if marshalErr != nil {
						return nil, fmt.Errorf("failed to marshal tool args: %w", marshalErr)
					}
					tcs = append(tcs, openAIToolCall{
						ID:   tc.ID,
						Type: "function",
						Function: struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						}{
							Name:      tc.Name,
							Arguments: string(argsJSON),
						},
					})
				}
				assistantMsg["tool_calls"] = tcs
			}
			raw, err = json.Marshal(assistantMsg)
		case "tool":
			for _, tr := range msg.ToolResults {
				toolMsg, marshalErr := json.Marshal(map[string]string{
					"role":         "tool",
					"tool_call_id": tr.ToolUseID,
					"content":      tr.Output,
				})
				if marshalErr != nil {
					return nil, fmt.Errorf("failed to marshal tool result: %w", marshalErr)
				}
				openaiMsgs = append(openaiMsgs, toolMsg)
			}
			continue
		}

		if err != nil {
			return nil, fmt.Errorf("failed to marshal message: %w", err)
		}
		openaiMsgs = append(openaiMsgs, raw)
	}

	// Convert tool definitions
	var openaiTools []openAIToolDef
	for _, td := range tools {
		def := openAIToolDef{Type: "function"}
		def.Function.Name = td.Name
		def.Function.Description = td.Description
		def.Function.Parameters = td.Parameters
		openaiTools = append(openaiTools, def)
	}

	reqBody := openAIStreamRequest{
		Model:         p.model,
		Messages:      openaiMsgs,
		Tools:         openaiTools,
		MaxTokens:     p.maxTokens,
		Stream:        true,
		StreamOptions: openAIStreamOptions{IncludeUsage: true},
	}

	jsonBody, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request: %w", err)
	}

	httpResp, cancel, err := p.send(ctx, jsonBody)
	if err != nil {
		if onEvent != nil {
			onEvent(llm.StreamEvent{
				Type:    llm.StreamEventError,
				Content: fmt.Sprintf("API request failed: %v", err),
			})
		}
		span.SetStatus(codes.Error, err.Error())
		return nil, fmt.Errorf("API request failed: %w", err)
	}
	defer cancel()
	defer func() { _ = httpResp.Body.Close() }()

	if httpResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(httpResp.Body)
		errMsg := fmt.Sprintf("API returned status %d: %s",
			httpResp.StatusCode, string(body))
		if onEvent != nil {
			onEvent(llm.StreamEvent{
				Type:    llm.StreamEventError,
				Content: errMsg,
			})
		}
		return nil, fmt.Errorf("%s", errMsg)
	}

	streamFailure := func(err error) (*llm.Response, error) {
		if onEvent != nil {
			onEvent(llm.StreamEvent{Type: llm.StreamEventError, Content: err.Error()})
		}
		span.SetStatus(codes.Error, err.Error())
		return nil, err
	}

	// Parse SSE stream
	var contentBuf, reasoningContent, reasoning strings.Builder
	var finishReason string
	var usage *openAIUsage

	// Track accumulated tool calls by index
	type pendingToolCall struct {
		ID       string
		Name     string
		ArgsJSON strings.Builder
	}
	toolCalls := make(map[int]*pendingToolCall)

	scanner := bufio.NewScanner(httpResp.Body)
	// Some servers send all arguments of a tool call in one chunk, which can
	// exceed the scanner's default 64 KiB line limit.
	scanner.Buffer(nil, maxStreamLine)
	for scanner.Scan() {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		line := scanner.Text()

		// Skip empty lines (SSE separators)
		if line == "" {
			continue
		}

		// End of stream
		if line == "data: [DONE]" {
			break
		}

		// Only process data lines
		if !strings.HasPrefix(line, "data: ") {
			continue
		}

		data := strings.TrimPrefix(line, "data: ")
		var chunk openAIStreamChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return streamFailure(fmt.Errorf("malformed SSE chunk: %w", err))
		}
		if chunk.Error != nil {
			return streamFailure(fmt.Errorf("model stream error: %s", chunk.Error.Message))
		}

		if len(chunk.Choices) == 0 {
			// May be a usage-only chunk
			if chunk.Usage != nil {
				usage = chunk.Usage
			}
			continue
		}

		choice := chunk.Choices[0]

		reasoningContent.WriteString(choice.Delta.ReasoningContent)
		reasoning.WriteString(choice.Delta.Reasoning)

		// Accumulate text content
		if choice.Delta.Content != "" {
			contentBuf.WriteString(choice.Delta.Content)
			if onEvent != nil {
				onEvent(llm.StreamEvent{
					Type:    llm.StreamEventTextDelta,
					Content: choice.Delta.Content,
				})
			}
		}

		// Accumulate tool call deltas
		for _, tcd := range choice.Delta.ToolCalls {
			tc, ok := toolCalls[tcd.Index]
			if !ok {
				tc = &pendingToolCall{}
				toolCalls[tcd.Index] = tc
			}
			if tcd.ID != "" {
				tc.ID = tcd.ID
			}
			if tcd.Function.Name != "" {
				tc.Name = tcd.Function.Name
			}
			if tcd.Function.Arguments != "" {
				tc.ArgsJSON.WriteString(tcd.Function.Arguments)
			}
		}

		// Capture finish reason
		if choice.FinishReason != nil {
			finishReason = *choice.FinishReason
		}

		// Capture usage if present in this chunk
		if chunk.Usage != nil {
			usage = chunk.Usage
		}
	}

	if err := scanner.Err(); err != nil {
		return streamFailure(fmt.Errorf("stream read error: %w", err))
	}
	if finishReason == "" {
		// Some compatible servers omit the finish reason after a text answer.
		// Never treat an empty stream or an unfinished tool call as successful.
		if len(toolCalls) != 0 {
			return streamFailure(fmt.Errorf("stream ended without a finish reason for a tool call"))
		}
		if strings.TrimSpace(contentBuf.String()) == "" {
			return streamFailure(fmt.Errorf("stream ended without a final answer or finish reason"))
		}
	}

	// Build response
	resp := &llm.Response{
		Content: contentBuf.String(),
	}

	// A server that fills both fields sends the same text twice.
	if reasoningContent.Len() > 0 {
		resp.Reasoning = llm.Reasoning{Field: "reasoning_content", Text: reasoningContent.String()}
	} else if reasoning.Len() > 0 {
		resp.Reasoning = llm.Reasoning{Field: "reasoning", Text: reasoning.String()}
	}

	switch finishReason {
	case "tool_calls":
		resp.StopReason = llm.StopReasonToolUse
	case "length":
		resp.StopReason = llm.StopReasonMaxTokens
	default:
		resp.StopReason = llm.StopReasonEndTurn
	}

	if usage != nil {
		resp.Usage = llm.Usage{
			InputTokens:  usage.PromptTokens,
			OutputTokens: usage.CompletionTokens,
			TotalTokens:  usage.TotalTokens,
		}
	}

	span.SetAttributes(
		telemetry.AttrLLMInputTokens.Int(resp.Usage.InputTokens),
		telemetry.AttrLLMOutputTokens.Int(resp.Usage.OutputTokens),
		telemetry.AttrLLMTotalTokens.Int(resp.Usage.TotalTokens),
		telemetry.AttrLLMStopReason.String(string(resp.StopReason)),
	)

	// Convert accumulated tool calls to response
	for i := 0; i < len(toolCalls); i++ {
		tc, ok := toolCalls[i]
		if !ok {
			continue
		}
		call := llm.ToolCall{ID: tc.ID, Name: tc.Name}
		rawArgs := tc.ArgsJSON.String()
		// Servers may send no arguments at all for a tool without parameters.
		if strings.TrimSpace(rawArgs) == "" && finishReason != "length" {
			rawArgs = "{}"
		}
		if err := json.Unmarshal([]byte(rawArgs), &call.Args); err != nil {
			call.Args = map[string]any{}
			call.ArgsError = err.Error()
		}
		resp.ToolCalls = append(resp.ToolCalls, call)
	}

	// Emit done event with usage info
	if onEvent != nil {
		onEvent(llm.StreamEvent{
			Type:  llm.StreamEventDone,
			Usage: resp.Usage,
		})
	}

	return resp, nil
}

// Model returns the configured model name
func (p *OpenAICompatProvider) Model() string {
	return p.model
}

// ProviderName returns the name of this provider
func (p *OpenAICompatProvider) ProviderName() string {
	return p.providerName
}

// Ensure OpenAICompatProvider implements Provider interface
var _ llm.Provider = (*OpenAICompatProvider)(nil)
