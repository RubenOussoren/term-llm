package serve

import (
	"encoding/json"

	"github.com/term-llm/term-llm/internal/app/serve/wire"
	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/tools"
)

type responsesModelSwapRequest struct {
	Mode     string `json:"mode,omitempty"`
	Fallback string `json:"fallback,omitempty"`
}

type responsesReasoningRequest struct {
	Effort  string `json:"effort,omitempty"`
	Mode    string `json:"mode,omitempty"`
	Context string `json:"context,omitempty"`
}

type responsesMultiAgentRequest struct {
	Enabled                bool `json:"enabled"`
	MaxConcurrentSubagents int  `json:"max_concurrent_subagents,omitempty"`
}

type responsesPromptCacheRequest struct {
	Mode string `json:"mode,omitempty"`
	TTL  string `json:"ttl,omitempty"`
}

type responsesBranchContextRequest struct {
	Mode  string `json:"mode,omitempty"`
	Focus string `json:"focus,omitempty"`
}

type responsesCreateRequest struct {
	UIContext           *tools.UIBrowserContext        `json:"ui_context,omitempty"`
	Agent               string                         `json:"agent,omitempty"`
	Model               string                         `json:"model"`
	Provider            string                         `json:"provider"`
	Input               json.RawMessage                `json:"input"`
	Tools               []json.RawMessage              `json:"tools,omitempty"`
	IncludeServerTools  bool                           `json:"include_server_tools,omitempty"`
	ToolChoice          json.RawMessage                `json:"tool_choice,omitempty"`
	ParallelToolCalls   *bool                          `json:"parallel_tool_calls,omitempty"`
	MaxOutputTokens     int                            `json:"max_output_tokens,omitempty"`
	Temperature         *float32                       `json:"temperature,omitempty"`
	TopP                *float32                       `json:"top_p,omitempty"`
	Stream              bool                           `json:"stream,omitempty"`
	PreviousResponseID  string                         `json:"previous_response_id,omitempty"`
	Branch              bool                           `json:"branch,omitempty"`
	BranchContext       *responsesBranchContextRequest `json:"branch_context,omitempty"`
	ExpectedRev         *int64                         `json:"expected_rev,omitempty"`
	IdempotencyKey      string                         `json:"idempotency_key,omitempty"`
	ContextPolicy       json.RawMessage                `json:"context_policy,omitempty"`
	RecoverUnsent       bool                           `json:"recover_unsent,omitempty"`
	ClientMessageID     string                         `json:"client_message_id,omitempty"`
	Swarm               bool                           `json:"swarm,omitempty"`
	Persistent          bool                           `json:"persistent,omitempty"`
	Truncation          json.RawMessage                `json:"truncation,omitempty"`
	ReasoningEffort     string                         `json:"reasoning_effort,omitempty"`
	ServiceTier         *string                        `json:"service_tier,omitempty"`
	Reasoning           *responsesReasoningRequest     `json:"reasoning,omitempty"`
	MultiAgent          *responsesMultiAgentRequest    `json:"multi_agent,omitempty"`
	PromptCacheOptions  *responsesPromptCacheRequest   `json:"prompt_cache_options,omitempty"`
	UseDefaultWorkspace bool                           `json:"use_default_workspace,omitempty"`
	NoProject           bool                           `json:"no_project,omitempty"`
	ProjectID           string                         `json:"project_id,omitempty"`
	WorktreeDir         string                         `json:"worktree_dir,omitempty"`
	ModelSwap           *responsesModelSwapRequest     `json:"model_swap,omitempty"`
	DictationFallback   string                         `json:"dictation_fallback,omitempty"`
	VoiceHandoverID     string                         `json:"voice_handover_id,omitempty"`
}

func responseRequestFingerprint(req responsesCreateRequest) (string, error) {
	// Transport keys and viewport diagnostics are not semantic request data.
	req.IdempotencyKey = ""
	req.UIContext = nil
	req.ContextPolicy = nil // A run-local hint, never part of replay identity.
	req.VoiceHandoverID = ""
	req.DictationFallback = ""
	return wire.ResponseRequestFingerprint(req)
}

func parseResponsesInput(input json.RawMessage) ([]core.Message, bool, error) {
	return wire.ParseResponsesInput(input, parseUserMessageContent)
}

var normalizeReasoningEffort = wire.NormalizeReasoningEffort
var normalizeProviderModelEffort = wire.NormalizeProviderModelEffort

var responsesUsagePayload = wire.ResponsesUsagePayload

func responsesFinalResponse(result serveRunResult, model string, respID string, created int64) map[string]any {
	response := map[string]any{
		"id":            respID,
		"object":        "response",
		"created":       created,
		"model":         model,
		"output":        wire.ResponsesFinalOutput(result.Text.String(), result.ToolCalls),
		"usage":         responsesUsagePayload(result.Usage),
		"session_usage": responsesUsagePayload(result.SessionUsage),
		"context_usage": result.ContextUsage,
	}
	return response
}
