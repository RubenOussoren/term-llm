package serve

import (
	"context"
	"fmt"
	"strings"

	"github.com/term-llm/term-llm/internal/agents"
	appruntime "github.com/term-llm/term-llm/internal/app/runtime"
	runapproval "github.com/term-llm/term-llm/internal/app/runtime/approval"
	mcpstart "github.com/term-llm/term-llm/internal/app/runtime/mcpstart"
	"github.com/term-llm/term-llm/internal/config"
	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/llm/engine"
	"github.com/term-llm/term-llm/internal/modelpolicy"
	runpkg "github.com/term-llm/term-llm/internal/run"
	"github.com/term-llm/term-llm/internal/session"
	"github.com/term-llm/term-llm/internal/skills"
	"github.com/term-llm/term-llm/internal/tools"
)

func (r *cmdRunner) prepareRunnerSettings(cfg *config.Config, agent *agents.Agent, req *runpkg.Request) (SessionSettings, error) {
	providerFlag := strings.TrimSpace(req.Provider)
	if providerFlag == "" && req.ParentModel.Provider == "" && !req.IsSubagent {
		providerFlag = strings.TrimSpace(r.defaults.Provider)
	}
	settings, err := r.resolveSettings(cfg, agent, *req, providerFlag)
	prior := r.defaults.RestoreSettings
	if err != nil || prior == nil || req.Engine != nil {
		return settings, err
	}
	// Restore the prior turn's settings except inputs resolved for this request.
	restored := *prior
	restored.MemoryPaths = settings.MemoryPaths
	restored.SystemPrompt, restored.Tools = settings.SystemPrompt, settings.Tools
	restored.BaseDir, restored.ShellWorkingDir = settings.BaseDir, settings.ShellWorkingDir
	restored.PrimaryWorkspace = settings.PrimaryWorkspace
	restored.Workspace = settings.Workspace
	restored.RequireExplicitWorkingDir = settings.RequireExplicitWorkingDir
	return restored, nil
}

func (r *cmdRunner) prepareRunnerMCP(load mcpstart.ConfigLoader, identity string, req *runpkg.Request, settings *SessionSettings) (*mcpstart.PreparedSelection, error) {
	if req.Engine != nil {
		return nil, nil
	}
	selection, err := mcpstart.PrepareSelection(identity, settings.MCP, req.MCPExplicit, r.errWriter(), load, mcpstart.PrepareOptions{Overlay: r.defaults.MCPOverlay})
	if err != nil {
		return nil, err
	}
	settings.MCP = selection.Durable
	if check := r.defaults.CheckMCPSelection; check != nil {
		if err := check(selection); err != nil {
			return nil, err
		}
	}
	return selection, nil
}

func selectedRunnerProvider(cfg *config.Config, selected appruntime.ModelSelection, req *runpkg.Request) (core.Provider, error) {
	if req.ProviderInstance != nil {
		return req.ProviderInstance, nil
	}
	provider, err := newChildAwareProvider(cfg, selected.Provider, selected.Model, req.ChildKind)
	if err != nil {
		return nil, fmt.Errorf("create selected provider %s:%s: %w", selected.Provider, selected.Model, err)
	}
	return provider, nil
}

func (r *cmdRunner) prepareRunnerEngine(cfg *config.Config, req *runpkg.Request, agent *agents.Agent, settings *SessionSettings, provider core.Provider, selected appruntime.ModelSelection, policy modelpolicy.Policy, store session.Store, approval runapproval.ResolvedMode, wireSpawn func(*config.Config, *tools.ToolManager, bool) error, skillsSetup *skills.Setup) (*engine.Engine, *tools.ToolManager, error) {
	if req.Engine != nil {
		req.Engine.ConfigureContextManagement(provider, cfg.DefaultProvider, selected.Model, cfg.AutoCompact)
		return req.Engine, nil, nil
	}
	eng, toolMgr, err := prepareChildAwareEngine(*req, cfg, *settings, provider, selected.Provider, selected.Model, approval, runapproval.RuntimeOptions{
		Headless:         r.defaults.ApprovalHeadless,
		PrepareCallbacks: r.defaults.ApprovalPrepare,
		WarningWriter:    r.errWriter(),
	}, wireSpawn, skillsSetup)
	if err != nil {
		return nil, nil, err
	}
	wireRunnerSessionHooks(cfg, store, *req, provider, eng, toolMgr)
	if toolMgr != nil {
		state := func() (modelpolicy.Policy, runpkg.ParentModel) {
			return policy, runpkg.ParentModel{Provider: selected.Provider, Model: selected.Model}
		}
		toolMgr.Registry.SetAgentModelAdmission(state, func(ctx context.Context, name, model string, inherited modelpolicy.Policy, parent runpkg.ParentModel) error {
			checker := &cmdRunner{baseCfg: r.baseCfg}
			_, _, _, _, err := checker.resolveRunModel(ctx, runpkg.Request{AgentName: name, Model: model, ModelPolicy: inherited, ParentModel: parent})
			return err
		})
		toolMgr.Registry.SetPlanStore(store)
	}
	if runnerHasAgentOutputTool(agent, req.Platform, settings.ExcludeTools) {
		appruntime.RegisterAgentOutputTool(agent.OutputTool, toolMgr, eng)
	}
	return eng, toolMgr, nil
}

func (r *cmdRunner) configureRunnerApproval(toolMgr *tools.ToolManager, approval runapproval.ResolvedMode, debug bool) error {
	if toolMgr == nil {
		return nil
	}
	if parent := r.defaults.ParentApprovalMgr; parent != nil {
		if err := toolMgr.ApprovalMgr.SetParent(parent); err != nil {
			return fmt.Errorf("set parent approval manager: %w", err)
		}
		return nil
	}
	runapproval.Report(r.errWriter(), r.defaults.ApprovalDiagnostics || r.defaults.Debug || debug, approval, toolMgr.ApprovalMgr)
	return nil
}

func (r *cmdRunner) bindRunnerSink(rt *serveRuntime, req *runpkg.Request, agent *agents.Agent, sink runpkg.EventSink) {
	if rt.platform == "web" && req.Engine == nil {
		rt.promptRenderer = r.newCompactionPromptRenderer(rt, req.SystemMessage)
	}
	rt.platformMessages = runnerChildPlatformMessages(agent, req.ChildKind)
	if askUser, ok := sink.(runpkg.AskUserPrompter); ok {
		gate, gated := sink.(runpkg.AskUserPrompterGate)
		if !gated || gate.AskUserAvailable() {
			rt.askUserFunc = askUser.AskUser
		}
	}
	rt.assistantSnapshotCB = req.OnAssistantSnapshot
	rt.responseCompletedCB = req.OnResponseCompleted
	rt.turnCompletedCB = req.OnTurnCompleted
	rt.compactionCB = req.OnCompaction
	if childSink, ok := sink.(*spawnRunSink); ok {
		childSink.SetResolvedModel(rt.modelPolicyConfig.DefaultProvider, rt.defaultModel)
		if rt.toolMgr != nil {
			if spawn := rt.toolMgr.GetSpawnAgentTool(); spawn != nil {
				spawn.SetEventCallback(childSink.ChildEvent)
			}
		}
		rt.statsCompactionCB = childSink.CompactionUsage
	}
	rt.syntheticUserCB = req.OnSyntheticUserMessage
}

func (r *cmdRunner) bindRunnerSession(ctx context.Context, rt *serveRuntime, req *runpkg.Request, store session.Store) error {
	if store != nil && !req.DeferSession {
		sess, err := r.ensureRunSession(ctx, store, *req, rt.provider, rt.modelPolicyConfig.DefaultProvider, rt.defaultModel, rt.agentName, *rt.settings)
		if err != nil {
			return err
		}
		rt.sessionMeta = sess
	}
	if rt.toolMgr != nil {
		workspaceSessionID := strings.TrimSpace(req.SessionID)
		if rt.sessionMeta != nil {
			workspaceSessionID = rt.sessionMeta.ID
		}
		if err := rt.toolMgr.ConfigureWorkspacePersistence(ctx, store, workspaceSessionID); err != nil {
			return err
		}
	}
	// Preserve the requested policy even when there is no manager or Auto had
	// nothing to review. An inactive policy must not be written into the manager.
	if rt.toolMgr == nil || (rt.approvalDefault == tools.ModeAuto && !rt.toolMgr.ApprovalMgr.GuardianReviewerAvailable()) {
		mode := rt.approvalDefault
		rt.approvalModeWithoutTools = &mode
	}
	return nil
}

func (r *cmdRunner) prepareRunnerRequest(ctx context.Context, rt *serveRuntime, req *runpkg.Request, agent *agents.Agent, preparedMCP *mcpstart.PreparedSelection, mcpLoad mcpstart.ConfigLoader) (core.Request, error) {
	caps := rt.provider.Capabilities()
	if !rt.borrowedEngine {
		if err := rt.prepareSkillServers(ctx, preparedMCP, req.ChildSkill, r.errWriter(), mcpstart.MCPOptions{
			PolicyIdentity: rt.mcpIdentity, ImplicitSelection: !req.MCPExplicit, Overlay: r.defaults.MCPOverlay, LoadConfig: mcpLoad,
			Provider: rt.provider, Model: rt.defaultModel, YoloMode: rt.yoloMode, ToolDiscovery: rt.modelPolicyConfig.ToolDiscovery,
		}); err != nil {
			return core.Request{}, err
		}
	}

	toolSpecs, err := runnerToolSpecs(rt, *req, agent, caps.ToolCalls)
	if err != nil {
		return core.Request{}, err
	}
	toolChoice := core.ToolChoice{}
	if len(toolSpecs) > 0 {
		toolChoice = core.ToolChoice{Mode: core.ToolChoiceAuto}
	}
	if req.ForceToolName != "" && caps.SupportsToolChoice {
		toolChoice = core.ToolChoice{Mode: core.ToolChoiceName, Name: req.ForceToolName}
	}
	var lastTurnToolChoice *core.ToolChoice
	if req.LastTurnForceToolName != "" && caps.SupportsToolChoice {
		choice := core.ToolChoice{Mode: core.ToolChoiceName, Name: req.LastTurnForceToolName}
		lastTurnToolChoice = &choice
	}

	mcpDiscovery := (rt.borrowedEngine && strings.TrimSpace(rt.settings.MCP) != "") || rt.mcpManager != nil
	llmReq := core.Request{
		SwarmModel:               req.SwarmModel,
		Model:                    rt.defaultModel,
		SessionID:                req.SessionID,
		CacheRoutingID:           runnerCacheRoutingID(rt.sessionMeta, req.CacheRoutingID),
		WorkingDir:               rt.settings.BaseDir,
		Tools:                    toolSpecs,
		ToolChoice:               toolChoice,
		LastTurnToolChoice:       lastTurnToolChoice,
		EnableToolDiscovery:      caps.ToolCalls && (req.EnableToolDiscovery || mcpDiscovery),
		ParallelToolCalls:        true,
		Search:                   rt.settings.Search,
		ForceExternalSearch:      rt.forceExternalSearch,
		DisableExternalWebFetch:  req.DisableExternalWebFetch,
		MaxTurns:                 rt.settings.MaxTurns,
		MaxOutputTokens:          rt.settings.MaxOutputTokens,
		ServiceTier:              req.ServiceTier,
		ServiceTierSet:           req.ServiceTierSet,
		Debug:                    rt.debug,
		DebugRaw:                 rt.debugRaw,
		ApprovalTranscriptPrefix: append([]core.Message(nil), req.ApprovalTranscriptPrefix...),
	}

	llmReq.Persistent, llmReq.Resume = req.Persistent, req.Continuation
	applyRecoveryRequestPolicy(&llmReq, *req)
	return llmReq, nil
}

func runnerApprovalInputs(req *runpkg.Request) []core.Message {
	inputMessages := requestInputMessages(*req)
	role := strings.TrimSpace(req.ApprovalRole)
	if role == "" {
		return inputMessages
	}
	for i := range inputMessages {
		if inputMessages[i].Role == core.RoleUser {
			inputMessages[i].ApprovalRole = role
		}
	}
	return inputMessages
}
