package serve

import (
	"errors"
	"strings"

	"github.com/term-llm/term-llm/internal/app/serve/wire"
	"github.com/term-llm/term-llm/internal/llm"
	"github.com/term-llm/term-llm/internal/llm/core"
)

// buildResponsesLLMRequest projects protocol options without taking ownership
// of runtime, persistence, admission, or execution.
func (s *serveServer) buildResponsesLLMRequest(req responsesCreateRequest, runtime *serveRuntime, sessionID string, firstParty bool) core.Request {
	searchFromTools, ptc, requested, passthrough := wire.ParseRequestedTools(req.Tools)
	toolChoice := parseToolChoice(req.ToolChoice)
	tools := appendResponsePassthroughTools(responseServerTools(runtime, requested, req.IncludeServerTools || firstParty), passthrough, runtime.toolMap)
	if len(tools) == 0 {
		toolChoice = core.ToolChoice{}
	}
	parallel := true
	if req.ParallelToolCalls != nil {
		parallel = *req.ParallelToolCalls
	}
	effort := normalizeReasoningEffort(req.ReasoningEffort)
	options := &core.ResponsesOptions{}
	if req.Reasoning != nil {
		if nested := normalizeReasoningEffort(req.Reasoning.Effort); nested != "" {
			effort = nested
		}
		options.ReasoningMode = req.Reasoning.Mode
		options.ReasoningContext = req.Reasoning.Context
	}
	if req.MultiAgent != nil {
		options.MultiAgent = core.MultiAgentOptions{Enabled: req.MultiAgent.Enabled, EnabledSet: true, MaxConcurrentSubagents: req.MultiAgent.MaxConcurrentSubagents}
	}
	if req.PromptCacheOptions != nil {
		options.PromptCache = core.PromptCacheOptions{Mode: req.PromptCacheOptions.Mode, TTL: req.PromptCacheOptions.TTL}
	}
	if ptc {
		options.ProgrammaticToolCalling.Enabled = true
		options.ProgrammaticToolCalling.EnabledSet = true
		for _, tool := range tools {
			for _, caller := range tool.AllowedCallers {
				if caller == "programmatic" {
					options.ProgrammaticToolCalling.Tools = append(options.ProgrammaticToolCalling.Tools, tool.Name)
					break
				}
			}
		}
	}
	if options.IsZero() {
		options = nil
	}
	out := core.Request{SessionID: sessionID, Model: strings.TrimSpace(req.Model), ReasoningEffort: effort, Responses: options, Tools: tools, ToolChoice: toolChoice, ParallelToolCalls: parallel, Search: runtime.search || searchFromTools, ForceExternalSearch: runtime.forceExternalSearch, MaxTurns: runtime.maxTurns, ToolMap: runtime.toolMap, Debug: runtime.debug, DebugRaw: runtime.debugRaw}
	if req.Persistent {
		// Admission rejects explicit effort. Ignore only inherited session defaults.
		out.ReasoningEffort = ""
		out.Persistent = core.NewPersistentTurn()
	}
	if req.ServiceTier != nil {
		out.ServiceTier = llm.NormalizeServiceTier(*req.ServiceTier)
		out.ServiceTierSet = true
	}
	if req.MaxOutputTokens > 0 {
		out.MaxOutputTokens = req.MaxOutputTokens
	}
	if req.Temperature != nil {
		out.Temperature = *req.Temperature
		out.TemperatureSet = true
	}
	if req.TopP != nil {
		out.TopP = *req.TopP
		out.TopPSet = true
	}
	return out
}

func (req responsesCreateRequest) validateTurnOptions(input []core.Message, firstParty, replaceHistory, supportsUnsent bool) error {
	singleUser := len(input) == 1 && input[0].Role == core.RoleUser
	if req.Swarm && (!firstParty || !singleUser || replaceHistory || req.Branch || req.RecoverUnsent || req.Persistent) {
		return errors.New("swarm requires one fresh Web UI user message without branching, recovery, or persistent mode")
	}
	if req.RecoverUnsent && (!supportsUnsent || !firstParty || !req.Stream || req.Branch || strings.TrimSpace(req.PreviousResponseID) == "" || !singleUser) {
		return errors.New("recover_unsent requires one streaming Web UI message in an existing conversation")
	}
	if req.Persistent && (!singleUser || req.Branch || req.Reasoning != nil || strings.TrimSpace(req.ReasoningEffort) != "" || req.MultiAgent != nil || len(req.Truncation) > 0) {
		return errors.New("persistent requires one new user message without branching, fixed reasoning, multi-agent or truncation options")
	}
	return nil
}

func (req responsesCreateRequest) resolveRuntimeTurnOptions(rt *serveRuntime, originalModel, provider, model string, explicitMode bool) (mode string, clearStale bool, swarm string, err error) {
	if req.Reasoning != nil {
		mode = req.Reasoning.Mode
	}
	mode, clearStale, err = validateResponseReasoningMode(provider, model, mode, explicitMode)
	if err == nil && req.Persistent {
		err = rt.modelPolicy.CheckPersistent(rt.modelPolicyConfig, rt.agentName, provider, model)
	}
	if err == nil && req.Swarm {
		swarm, err = req.resolveSwarmModel(rt.providerKey, originalModel, model)
	}
	return
}

func (req responsesCreateRequest) resolveSwarmModel(provider, originalModel, effectiveModel string) (string, error) {
	// Use the selected runtime's key, never its provider display name or the
	// caller's attempted override of a locked session model.
	provider = strings.TrimSpace(provider)
	effort := req.ReasoningEffort
	if req.Reasoning != nil && normalizeReasoningEffort(req.Reasoning.Effort) != "" {
		effort = req.Reasoning.Effort
	}
	model, effort := normalizeProviderModelEffort(provider, effectiveModel, effort)
	// The Responses runtime separates model identity and effort. Preserve an
	// existing supported suffix only when it still describes the selected model.
	if effort != "" {
		for _, candidate := range []string{effectiveModel, strings.TrimSpace(originalModel)} {
			if _, suffix := llm.BaseModelAndEffortForProvider(provider, candidate); candidate == model+"-"+effort && suffix == effort {
				return core.SwarmSelector(provider, candidate)
			}
		}
	}
	return core.SwarmSelector(provider, model)
}
