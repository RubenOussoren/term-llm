package chat

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/term-llm/term-llm/internal/agents"
	appmemory "github.com/term-llm/term-llm/internal/app/memory"
	"github.com/term-llm/term-llm/internal/app/runtime"
	runapproval "github.com/term-llm/term-llm/internal/app/runtime/approval"
	"github.com/term-llm/term-llm/internal/app/runtime/bootstrap"
	runtimeguardian "github.com/term-llm/term-llm/internal/app/runtime/guardian"
	"github.com/term-llm/term-llm/internal/app/runtime/mcpstart"
	appserve "github.com/term-llm/term-llm/internal/app/serve"
	appusage "github.com/term-llm/term-llm/internal/app/usage"
	"github.com/term-llm/term-llm/internal/config"
	"github.com/term-llm/term-llm/internal/llm"
	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/llm/debug"
	"github.com/term-llm/term-llm/internal/llm/engine"
	"github.com/term-llm/term-llm/internal/mcp"
	"github.com/term-llm/term-llm/internal/modelpolicy"
	runpkg "github.com/term-llm/term-llm/internal/run"
	scratchwire "github.com/term-llm/term-llm/internal/scratch/wire"
	"github.com/term-llm/term-llm/internal/session"
	"github.com/term-llm/term-llm/internal/skills"
	"github.com/term-llm/term-llm/internal/tools"
	"github.com/term-llm/term-llm/internal/tui/chat"
)

// chatSessionLaunch describes one session runtime to construct: the initial
// launch, a quit-and-relaunch iteration, or an in-process session switch.
type chatSessionLaunch struct {
	initialText           string
	cliAgent              string
	resumeRequested       bool
	resumeID              string
	handoverAutoSend      string
	relaunchHandoff       *chatRelaunchHandoff
	config                *config.Config
	warningSink           io.Writer
	skipOverlayAutoSelect bool
	carryOverlayMCP       []string
	refreshPrompt         bool
}

// chatSessionRuntime owns every per-session resource behind a visible chat
// model. Exactly one runtime is wired to the Bubble Tea program at a time; an
// in-process session switch builds a replacement runtime and disposes (or
// transfers to the MainRunManager) the previous one without restarting the
// program, so the terminal never leaves the alternate screen.
type chatSessionRuntime struct {
	model         *chat.Model
	store         session.Store
	storeCleanup  func()
	storeWarnings *TUIWarningWriter
	sess          *session.Session
	toolMgr       *tools.ToolManager
	approvalMgr   *tools.ApprovalManager
	spawnRunner   *appserve.SpawnAgentRunner
	useAltScreen  bool
	// cleanupResources is once-guarded: drains sub-agents, stops MCP, closes
	// Guardian and the debug logger, then closes the session store.
	cleanupResources func()
	// restoreTitle resets the terminal title once for this runtime's model.
	restoreTitle func()
}

func (r *chatInvocation) buildChatSessionRuntime(ctx context.Context, launch chatSessionLaunch, mainRuns *chat.MainRunManager) (*chatSessionRuntime, error) {
	mcpOverlay, err := resolveChatMCPOverlay(&r.opts)
	if err != nil {
		return nil, err
	}
	cfg := launch.config
	if cfg == nil {
		cfg, err = r.deps.LoadConfig()
		if err != nil {
			return nil, err
		}
	}
	loadMCP := mcpstart.ProxyLoader(cfg, mcpstart.OverlayLoader(mcpOverlay, r.deps.LoadMCPConfig))
	// The initial runtime shares the exact launch snapshot used to construct the
	// terminal-host manager. Session switches and relaunches pass nil and reload.
	rawConfigInstructions := cfg.Chat.Instructions

	// Initialize session store EARLY so resume can override settings before tool/MCP setup.
	runtimeSessionStore, runtimeMemoryPaths := r.deps.SessionStore, r.deps.MemoryPaths
	// Store warnings are raised in the background for the whole TUI lifetime, so
	// they route through the program instead of stderr once it is rendering.
	storeWarnings, finishWarningsBuild := NewSessionWarningWriter(r.deps.Stderr, launch.warningSink)
	defer finishWarningsBuild()
	warnings := storeWarnings
	store, storeCleanup := runtime.InitSessionStoreWith(cfg, storeWarnings, runtimeSessionStore)
	var spawnRunner *appserve.SpawnAgentRunner
	// Failure path: release everything constructed so far, newest first. The
	// success path hands cleanup ownership to the returned runtime.
	built := false
	var failureCleanup []func()
	defer func() {
		if built {
			return
		}
		for i := len(failureCleanup) - 1; i >= 0; i-- {
			failureCleanup[i]()
		}
	}()
	failureCleanup = append(failureCleanup, storeCleanup)

	sess, err := loadChatResumeSession(store, launch)
	if err != nil {
		return nil, err
	}
	agent, effectiveAgent, err := loadChatSessionAgent(cfg, launch.cliAgent, sess)
	if err != nil {
		return nil, err
	}
	preparedMCP, err := prepareChatExplicitMCP(r.opts, agents.PolicyIdentity(agent), warnings, loadMCP, mcpOverlay)
	if err != nil {
		return nil, err
	}
	// Normalize persisted directory metadata before resolving any prompt,
	// project instructions, or skills. A missing worktree falls back to the
	// root/process directory through the same path used for tool binding.
	if err := appserve.RestoreWorktreeBinding(context.Background(), store, sess, nil); err != nil {
		fmt.Fprintf(warnings, "warning: failed to restore session directory: %v\n", err)
	}
	runtimeDir := runtime.EffectiveSessionDirectory(sess)

	promptPrep, err := prepareChatPromptWindow(ctx, store, sess, effectiveAgent, runtimeDir, r.opts.Changed.System || launch.refreshPrompt)
	if err != nil {
		return nil, err
	}
	defer promptPrep.fail()
	settings, err := r.resolveChatSessionSettings(cfg, agent, sess, promptPrep, runtimeDir, rawConfigInstructions, runtimeMemoryPaths)
	if err != nil {
		return nil, err
	}

	resolvedApproval, err := r.resolveChatSessionApproval(cfg, sess)
	if err != nil {
		return nil, err
	}
	desiredApprovalMode := resolvedApproval.Mode
	resolvedYolo := desiredApprovalMode == tools.ModeYolo

	if err := admitChatSessionModel(ctx, cfg, agent, sess, r.opts.Provider, warnings); err != nil {
		return nil, err
	}
	bootstrap.InitThemeFromConfig(cfg)
	normalizeChatTerminalTitle(cfg, warnings)

	// Create LLM provider and engine
	provider, err := llm.NewProvider(cfg)
	if err != nil {
		return nil, err
	}
	effectivePolicy := runtime.ModelPolicyForSession(sess, agent)
	engine, fastProvider, debugLogger := r.newChatSessionEngine(cfg, store, provider, effectivePolicy, warnings)
	failureCleanup = append(failureCleanup, func() {
		if debugLogger != nil {
			debugLogger.Close()
		}
	})

	// Initialize tools if enabled (using possibly-updated settings from resume)
	appserve.AlignSettingsToActiveProvider(&settings, cfg, provider)
	enabledLocalTools := tools.ParseToolsFlag(settings.Tools)
	toolMgr, err := setupChatSessionTools(cfg, &settings, engine, store, sess, warnings)
	if err != nil {
		return nil, err
	}
	approvalMgr, err := buildChatHandoverApprovalManager(cfg, settings)
	if err != nil {
		return nil, err
	}
	// A failed build must close the child runner and Guardian before the
	// debug logger so provider cleanup can still emit diagnostics.
	// The closure reads approvalMgr so the toolMgr reassignment below is seen.
	failureCleanup = append(failureCleanup, func() {
		if spawnRunner != nil {
			appserve.ShutdownSpawnAgentRunner(spawnRunner)
		}
		if approvalMgr != nil {
			approvalMgr.Close()
		}
	})
	if toolMgr != nil {
		approvalMgr = toolMgr.ApprovalMgr
	}
	if err := runtimeguardian.ApplyResolvedMode(cfg, approvalMgr, resolvedApproval, runapproval.RuntimeOptions{
		PrepareCallbacks: true,
		WarningWriter:    storeWarnings,
	}); err != nil {
		return nil, err
	}
	spawnRunner, err = wireChatSessionSpawnRunner(cfg, toolMgr, resolvedYolo, store, sess, runtimeSessionStore, runtimeMemoryPaths)
	if err != nil {
		return nil, err
	}
	runapproval.Report(warnings, r.opts.Debug, resolvedApproval, approvalMgr)

	// Initialize skills system
	agentSkills := ""
	if agent != nil {
		agentSkills = agent.Skills
	}
	skillsSetup := appserve.SetupSkillsInDir(&cfg.Skills, r.opts.Skills, agentSkills, warnings, runtimeDir)

	appserve.RegisterSkillToolWithEngine(engine, toolMgr, skillsSetup)
	// Store resolved instructions in config for chat TUI
	cfg.Chat.Instructions = finalizeChatSkillPrompt(settings.SystemPrompt, skillsSetup, promptPrep)

	spawnRunner, err = ensureChatSkillRunner(spawnRunner, skillsSetup, cfg, resolvedYolo, approvalMgr, store, sess, toolMgr, runtimeDir, runtimeSessionStore, runtimeMemoryPaths)
	if err != nil {
		return nil, err
	}

	providerKey, modelName, agentName := finalizeChatRunIdentity(cfg, provider, agent, sess, store, desiredApprovalMode)

	preparedMCP, mcpManager, err := resolveChatRuntimeMCP(preparedMCP, agent, settings.MCP, r.opts.Changed.MCP, warnings, loadMCP, mcpOverlay, launch)
	if err != nil {
		return nil, err
	}
	failureCleanup = append(failureCleanup, mcpManager.StopAll)
	settings.MCP, err = prepareChatMCP(ctx, preparedMCP, store, sess)
	if err != nil {
		return nil, err
	}
	configureChatMCPServers(ctx, mcpManager, provider, modelName, resolvedYolo, settings.MCP, warnings)

	runpkg.BindSkillMCP(ctx, engine, skillsSetup, mcp.SkillMCPFor(mcpManager))
	cfg.Chat.Instructions = refreshChatPreloadedPrompt(cfg.Chat.Instructions, skillsSetup, promptPrep)
	cfg.Chat.Instructions, settings.Tools, err = commitChatPromptWindow(ctx, store, sess, promptPrep, cfg.Chat.Instructions, settings.Tools)
	if err != nil {
		return nil, err
	}

	if err := selectChatResumedSession(store, sess); err != nil {
		return nil, err
	}

	// Resolve force external search setting
	forceExternalSearch := bootstrap.ResolveForceExternalSearch(cfg, r.opts.NativeSearch, r.opts.NoNativeSearch)

	// Only enable alt-screen when stdout is a terminal (avoid corrupting piped output)
	// Disable alt-screen in auto-send mode for clean output
	autoSendMode := len(r.opts.AutoSend) > 0
	useAltScreen := r.deps.StdoutIsTerminal() && !autoSendMode

	// Create chat model
	chatPlatformMessage := ""
	if agent != nil {
		chatPlatformMessage = agent.PlatformMessages.For("chat")
	}
	// The /model picker lists configured providers only; probe local logins in
	// the background so opening it never waits on them.
	llm.DefaultProviderCredentials.Warm(cfg)
	model := chat.NewWithFastProviderAndApproval(cfg, provider, fastProvider, engine, providerKey, modelName, mcpManager, settings.MaxTurns, forceExternalSearch, r.opts.NoWebFetch, settings.Search, enabledLocalTools, settings.Tools, settings.MCP, false, launch.initialText, store, sess, useAltScreen, r.opts.AutoSend, autoSendMode, r.opts.TextMode, agentName, chatPlatformMessage, resolvedYolo, desiredApprovalMode, toolMgr)
	scratchwire.Bind(cfg, store, model.SessionID(), provider, engine, toolMgr)
	scratchwire.StartupSweep(cfg, store)
	model.SetStrictMCPBaseline(preparedMCP.Durable, sess == nil)
	model.SetUserSelection(r.user)
	model.SetModelPolicy(effectivePolicy)
	liveState := bindChatLiveModelPolicy(cfg, model, spawnRunner, toolMgr, effectivePolicy, runpkg.ParentModel{Provider: providerKey, Model: modelName})
	model.SetProviderUsageFetcher(appusage.NewLiveFetcher(cfg))
	model.SetAgentMentionCapability(RuntimeAgentMentionCapability{Engine: model.CurrentAgentMentionEngine, Manager: toolMgr})
	if sess != nil {
		model.SetConversationBranch(sessionIsConversationBranch(context.Background(), store, sess.ID))
	}
	restoreTerminalTitle := configureChatTerminalModel(model, agent)
	model.SetRootContext(ctx)
	agentOwner := &runtime.AgentHostOwner{}
	model.SetRunner(appserve.NewCmdRunner(cfg, appserve.RunnerOptions{
		AgentOwner:         agentOwner,
		Provider:           r.opts.Provider,
		ConfigSet:          true,
		ConfigProvider:     cfg.Chat.Provider,
		ConfigModel:        cfg.Chat.Model,
		ConfigInstructions: cfg.Chat.Instructions,
		ConfigMaxTurns:     cfg.Chat.MaxTurns,
		Tools:              settings.Tools,
		ReadDirs:           append([]string(nil), r.opts.ReadDirs...),
		WriteDirs:          append([]string(nil), r.opts.WriteDirs...),
		ShellAllow:         append([]string(nil), r.opts.ShellAllow...),
		MaxTurns:           settings.MaxTurns,
		DefaultMaxTurns:    200,
		Search:             settings.Search,
		NoSearch:           r.opts.NoSearch,
		NativeSearch:       r.opts.NativeSearch,
		NoNativeSearch:     r.opts.NoNativeSearch,
		ApprovalMode:       resolvedApproval.Mode,
		ApprovalModeSet:    true,
		ApprovalSource:     resolvedApproval.Source,
		Debug:              r.opts.Debug,
		DebugRaw:           r.opts.DebugRaw,
		ErrWriter:          ChildProgressWriter(),
		Store:              store,
		SessionStore:       runtimeSessionStore,
		MemoryPaths:        runtimeMemoryPaths,
		ParentApprovalMgr:  approvalMgr,
	}))
	model.SetChildRunner(spawnRunner)
	model.SetCommitMutationCoordinator(appserve.CommitRootCoordinator{})
	model.SetMainRunManager(mainRuns)

	applyChatRelaunchHandoff(model, launch.handoverAutoSend, launch.relaunchHandoff)
	model.SetSideQuestionProviderFactory(func(providerKey, modelName string) (core.Provider, error) {
		if strings.TrimSpace(providerKey) == "" {
			providerKey = provider.Name()
		}
		if err := effectivePolicy.CheckWithConfig(cfg, agentName, providerKey, modelName); err != nil {
			return nil, err
		}
		return llm.NewProviderByName(cfg, providerKey, modelName)
	})
	model.SetHandoverApprovalManager(approvalMgr)
	model.PersistApprovalMode(desiredApprovalMode)

	// Wire agent resolver, lister, and current agent for /handover support
	model.SetAgentResolver(runtime.LoadAgent)
	currentRuntimeContext := chat.RuntimeSystemContext{
		SystemPrompt: cfg.Chat.Instructions,
		ApplySkills:  skillContextApplier(skillsSetup),
		Skills:       skillsSetup,
		PromptFrozen: true,
	}
	initialSessionID := model.SessionID()
	model.SetRuntimeSystemContextResolver(r.newRuntimeSystemContextResolver(cfg, rawConfigInstructions, agent, initialSessionID, model.SessionID, runtimeMemoryPaths), currentRuntimeContext)
	model.SetHandoverSystemPromptResolver(func(targetAgent *agents.Agent, providerKey, modelName string) (string, error) {
		return r.resolveChatHandoverSystemPrompt(targetAgent, providerKey, modelName, runtimeMemoryPaths)
	})
	model.SetAgentLister(runtime.ListAgentNames)
	if agent != nil {
		model.SetCurrentAgent(agent)
	}

	cleanupResources := chatRuntimeCleanup(engine, spawnRunner, agentOwner, mcpManager, approvalMgr, debugLogger, storeCleanup)

	built = true
	compactionHook, updateCompactionPrompt := newChatCompactionPromptHook(r, cfg, rawConfigInstructions, liveState, model.SkillsSetup, agentName, runtimeMemoryPaths, cfg.Chat.Instructions, r.opts.Changed.System, r.opts.SystemMessage, warnings)
	model.SetCompactionPromptHook(compactionHook)
	installChatSessionInputsObserver(model, store, sess != nil && promptPrep.ticket != nil, updateCompactionPrompt)
	return &chatSessionRuntime{
		model:            model,
		store:            store,
		storeCleanup:     storeCleanup,
		storeWarnings:    storeWarnings,
		sess:             sess,
		toolMgr:          toolMgr,
		approvalMgr:      approvalMgr,
		spawnRunner:      spawnRunner,
		useAltScreen:     useAltScreen,
		cleanupResources: cleanupResources,
		restoreTitle:     restoreTerminalTitle,
	}, nil
}

func relabelResumedSession(sess *session.Session, provider, key, model string) {
	// Mirror the store's identity check before overwriting the in-memory labels.
	if sess.Provider != provider || sess.ProviderKey != key || sess.Model != model {
		sess.LastContextWindow = 0
	}
	sess.Provider, sess.ProviderKey, sess.Model = provider, key, model
}

func loadChatResumeSession(store session.Store, launch chatSessionLaunch) (*session.Session, error) {
	if !launch.resumeRequested {
		return nil, nil
	}
	if store == nil {
		return nil, fmt.Errorf("session storage is disabled; cannot resume")
	}
	return resolveChatResumeSession(context.Background(), store, launch.resumeID)
}

func loadChatSessionAgent(cfg *config.Config, cliAgent string, sess *session.Session) (*agents.Agent, string, error) {
	if sess == nil {
		name := strings.TrimSpace(cliAgent)
		agent, err := runtime.LoadAgent(name, cfg)
		return agent, name, err
	}
	// A saved session's agent reference wins on resume, even if it is empty.
	name := strings.TrimSpace(sess.Agent)
	agent, err := runtime.LoadPersistedAgent(name, cfg)
	if err == nil && agent == nil && name != "" {
		err = fmt.Errorf("agent not found: %s", name)
	}
	return agent, name, err
}

func (r *chatInvocation) resolveChatSessionSettings(cfg *config.Config, agent *agents.Agent, sess *session.Session, promptPrep chatPromptPreparation, runtimeDir, rawConfigInstructions string, runtimeMemoryPaths appmemory.Paths) (appserve.SessionSettings, error) {
	// Resolve all settings: CLI > agent > config (resume overrides applied below).
	settings, err := appserve.ResolveSettingsInDir(cfg, agent, appserve.CLIFlags{
		Provider:         r.opts.Provider,
		PinnedPrompt:     promptPrep.pinnedPrompt,
		Inputs:           promptPrep.selected,
		ToolsSet:         r.opts.Changed.Tools,
		SystemMessageSet: r.opts.Changed.System,
		Tools:            r.opts.Tools,
		ReadDirs:         r.opts.ReadDirs,
		WriteDirs:        r.opts.WriteDirs,
		ShellAllow:       r.opts.ShellAllow,
		MCP:              r.opts.MCP,
		SystemMessage:    r.opts.SystemMessage,
		MaxTurns:         r.opts.MaxTurns,
		MaxTurnsSet:      r.opts.Changed.MaxTurns,
		Search:           r.opts.Search,
		NoSearch:         r.opts.NoSearch,
		Platform:         "chat",
		MemoryPaths:      runtimeMemoryPaths,
	}, cfg.Chat.Provider, cfg.Chat.Model, rawConfigInstructions, cfg.Chat.MaxTurns, 200, runtimeDir)
	if err != nil {
		return appserve.SessionSettings{}, err
	}
	settings.PrimaryWorkspace = runtimeDir
	applyChatSearchDefault(&settings, r.opts.NoSearch, sess, agent != nil)

	// Saved session settings win on resume.
	if sess != nil {
		settings.Search = runtime.ResumedSessionSearch(settings.Search, sess.Search, r.opts.Changed.Search, r.opts.NoSearch)
		if !r.opts.Changed.Tools && agent == nil {
			settings.Tools = sess.Tools
		}
		if !r.opts.Changed.MCP {
			settings.MCP = sess.MCP
		}
		settings.SessionID = sess.ID
	}
	return settings, nil
}

func (r *chatInvocation) resolveChatSessionApproval(cfg *config.Config, sess *session.Session) (runapproval.ResolvedMode, error) {
	// Resolve requested approval policy before runtime guardian setup so a
	// temporary interactive fallback does not change what the session persists.
	var persistedApprovalMode *session.SessionApprovalMode
	if sess != nil {
		persistedApprovalMode = &sess.ApprovalMode
	}
	if r.deps.ResolveApproval == nil {
		return runapproval.ResolvedMode{}, fmt.Errorf("chat approval resolver is required")
	}
	resolvedApproval, err := r.deps.ResolveApproval(cfg, persistedApprovalMode, r.handoverApproval, r.opts.Approval)
	if err != nil {
		return runapproval.ResolvedMode{}, err
	}
	desiredApprovalMode := resolvedApproval.Mode
	r.opts.Approval = desiredApprovalMode.String()
	r.opts.Yolo = desiredApprovalMode == tools.ModeYolo
	r.opts.AutoApproval = desiredApprovalMode == tools.ModeAuto
	return resolvedApproval, nil
}

func normalizeChatTerminalTitle(cfg *config.Config, warnings io.Writer) {
	titleMode, titleModeOK := chat.ParseTerminalTitleMode(cfg.Chat.TerminalTitle)
	if !titleModeOK {
		fmt.Fprintf(warnings, "warning: unknown chat.terminal_title %q; using %q\n", cfg.Chat.TerminalTitle, titleMode)
	}
	cfg.Chat.TerminalTitle = string(titleMode)
	if err := chat.ValidateTerminalTitleFormat(cfg.Chat.TerminalTitleFormat); err != nil {
		fmt.Fprintf(warnings, "warning: invalid chat.terminal_title_format %q: %v; using default title format\n", cfg.Chat.TerminalTitleFormat, err)
		cfg.Chat.TerminalTitleFormat = ""
	}
}

func admitChatSessionModel(ctx context.Context, cfg *config.Config, agent *agents.Agent, sess *session.Session, providerFlag string, warnings io.Writer) error {
	input := runtime.ModelSelectionInput{Agent: agent, CmdProvider: cfg.Chat.Provider, CmdModel: cfg.Chat.Model, ProviderFlag: providerFlag}
	if sess != nil {
		input.Inherited = sess.ModelPolicy
		resumeProvider := runtime.ResolveSessionProviderKey(cfg, sess)
		if resumeProvider == "" {
			resumeProvider = cfg.DefaultProvider
			fmt.Fprintf(warnings, "warning: unable to infer provider for session %s; falling back to %s\n", session.ShortID(sess.ID), resumeProvider)
		}
		input.ProviderFlag = resumeProvider
		if model := strings.TrimSpace(sess.Model); model != "" {
			input.ProviderFlag += ":" + model
		}
	}
	_, _, err := runtime.SelectRunModel(ctx, cfg, input)
	return err
}

func setupChatSessionTools(cfg *config.Config, settings *appserve.SessionSettings, engine *engine.Engine, store session.Store, sess *session.Session, warnings io.Writer) (*tools.ToolManager, error) {
	toolMgr, err := settings.SetupToolManager(cfg, engine)
	if err != nil || toolMgr == nil {
		return nil, err
	}
	toolMgr.Registry.SetPlanStore(store)
	var workspaceSessionID string
	if sess != nil {
		workspaceSessionID = sess.ID
	}
	if err := toolMgr.ConfigureWorkspacePersistence(context.Background(), store, workspaceSessionID); err != nil {
		return nil, err
	}
	if sess != nil {
		if err := appserve.RestoreWorktreeBinding(context.Background(), store, sess, toolMgr); err != nil {
			fmt.Fprintf(warnings, "warning: failed to restore worktree binding: %v\n", err)
		}
	}
	return toolMgr, nil
}

func ensureChatSkillRunner(existing *appserve.SpawnAgentRunner, setup *skills.Setup, cfg *config.Config, yolo bool, approvalMgr *tools.ApprovalManager, store session.Store, sess *session.Session, toolMgr *tools.ToolManager, runtimeDir string, runtimeSessionStore runtime.SessionStoreOverrides, runtimeMemoryPaths appmemory.Paths) (*appserve.SpawnAgentRunner, error) {
	// Isolated skills can need a child runner even without a spawn_agent tool.
	if setup == nil || existing != nil {
		return existing, nil
	}
	var parentSessionID string
	if sess != nil {
		parentSessionID = sess.ID
	}
	runner, err := appserve.NewSpawnAgentRunnerWithStore(cfg, yolo, approvalMgr, store, parentSessionID)
	if err != nil {
		return runner, fmt.Errorf("initialize isolated skill runner: %w", err)
	}
	runner.SetRuntimeInputs(runtimeSessionStore, runtimeMemoryPaths)
	runner.SetBaseDirFunc(func() string {
		if toolMgr != nil {
			if dir := strings.TrimSpace(toolMgr.BaseDir()); dir != "" {
				return dir
			}
		}
		if sess == nil {
			return runtimeDir
		}
		if dir := strings.TrimSpace(sess.WorktreeDir); dir != "" {
			return dir
		}
		if dir := strings.TrimSpace(sess.CWD); dir != "" {
			return dir
		}
		return runtimeDir
	})
	return runner, nil
}

func bindChatLiveModelPolicy(cfg *config.Config, model *chat.Model, spawnRunner *appserve.SpawnAgentRunner, toolMgr *tools.ToolManager, effectivePolicy modelpolicy.Policy, liveModel runpkg.ParentModel) func() (modelpolicy.Policy, runpkg.ParentModel) {
	var liveModelMu sync.RWMutex
	liveState := func() (modelpolicy.Policy, runpkg.ParentModel) {
		liveModelMu.RLock()
		defer liveModelMu.RUnlock()
		return effectivePolicy, liveModel
	}
	if spawnRunner != nil {
		spawnRunner.SetModelPolicySource(func() appserve.ParentModelState {
			p, parent := liveState()
			return appserve.ParentModelState{Policy: p, Provider: parent.Provider, Model: parent.Model}
		})
	}
	if toolMgr != nil && toolMgr.Registry != nil {
		toolMgr.Registry.SetAgentModelAdmission(liveState, func(ctx context.Context, name, override string, inherited modelpolicy.Policy, parent runpkg.ParentModel) error {
			return appserve.NewRunner(cfg, appserve.RunnerOptions{}).CheckAgentModel(ctx, runpkg.Request{AgentName: name, Model: override, ModelPolicy: inherited, ParentModel: parent})
		})
	}
	model.SetModelSwitchHook(func(key, name string) {
		liveModelMu.Lock()
		liveModel = runpkg.ParentModel{Provider: key, Model: name}
		liveModelMu.Unlock()
	})
	model.SetFastProviderResolver(func(key, name string) (core.Provider, error) {
		return runtime.AuxProviderForPolicy(cfg, effectivePolicy, runtime.ModelSelection{Provider: key, Model: name}, key, cfg.DefaultProvider)
	})
	return liveState
}

func applyChatRelaunchHandoff(model *chat.Model, autoSend string, handoff *chatRelaunchHandoff) {
	if autoSend != "" {
		model.SetHandoverAutoSend(autoSend)
	}
	if handoff == nil {
		return
	}
	if handoff.branchPrefill != "" {
		model.SetBranchPrefill(handoff.branchPrefill)
		handoff.branchPrefill = ""
	}
	if handoff.branchPathNotes != nil {
		model.SetBranchPathNotes(handoff.branchPathNotes)
		handoff.branchPathNotes = nil
	}
	if handoff.branchAutoSend != "" {
		model.SetBranchAutoSend(handoff.branchAutoSend)
		handoff.branchAutoSend = ""
	}
}

func chatRuntimeCleanup(engine *engine.Engine, spawnRunner *appserve.SpawnAgentRunner, agentOwner *runtime.AgentHostOwner, mcpManager *mcp.Manager, approvalMgr *tools.ApprovalManager, debugLogger *debug.Logger, storeCleanup func()) func() {
	var cleanupOnce sync.Once
	return func() {
		cleanupOnce.Do(func() {
			engine.CloseCodeMode()
			if spawnRunner != nil {
				appserve.ShutdownSpawnAgentRunner(spawnRunner)
			}
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = agentOwner.Shutdown(shutdownCtx)
			cancel()
			mcpManager.StopAll()
			if approvalMgr != nil {
				approvalMgr.Close()
			}
			if debugLogger != nil {
				debugLogger.Close()
			}
			storeCleanup()
		})
	}
}

func (r *chatInvocation) newChatSessionEngine(cfg *config.Config, store session.Store, provider core.Provider, effectivePolicy modelpolicy.Policy, warnings io.Writer) (*engine.Engine, core.Provider, *debug.Logger) {
	fastProvider, fastErr := runtime.AuxProviderForPolicy(cfg, effectivePolicy, runtime.ModelSelection{Provider: cfg.DefaultProvider, Model: bootstrap.ActiveModel(cfg)}, cfg.DefaultProvider)
	if fastErr != nil {
		fmt.Fprintf(warnings, "warning: fast provider setup failed: %v\n", fastErr)
	}
	engine := runtime.NewEngine(provider, cfg)
	engine.SetCodeModeCellIDReserver(session.CodeCellIDReserver(store))
	engine.SetSessionRecords(session.EngineRecords(store))

	// Set up debug logger if enabled.
	// We close the logger manually after MCP cleanup (not via defer) because
	// MCP servers may still log during shutdown, and the TUI blocks until exit.
	debugLogger, debugLoggerErr := r.deps.CreateDebugLogger(cfg)
	if debugLoggerErr != nil {
		fmt.Fprintf(warnings, "warning: %v\n", debugLoggerErr)
	}
	if debugLogger != nil {
		engine.SetDebugLogger(debugLogger)
	}
	return engine, fastProvider, debugLogger
}

func wireChatSessionSpawnRunner(cfg *config.Config, toolMgr *tools.ToolManager, yolo bool, store session.Store, sess *session.Session, sessionStore runtime.SessionStoreOverrides, memoryPaths appmemory.Paths) (*appserve.SpawnAgentRunner, error) {
	if toolMgr == nil {
		return nil, nil
	}
	var id string
	if sess != nil {
		id = sess.ID
	}
	return appserve.WireSpawnAgentRunnerWithInputs(cfg, toolMgr, yolo, store, id, 0, sessionStore, memoryPaths)
}

func finalizeChatRunIdentity(cfg *config.Config, provider core.Provider, agent *agents.Agent, sess *session.Session, store session.Store, desiredApprovalMode tools.ApprovalMode) (string, string, string) {
	// Determine model name
	modelName := getModelName(cfg)
	if modelName == "" && !provider.Capabilities().ManagesOwnContext {
		modelName = runtime.ExtractModelFromProviderName(provider.Name())
	}
	providerKey := cfg.DefaultProvider

	// Normalize resumed session metadata to canonical provider key + active model.
	agentName := ""
	if agent != nil {
		agentName = agents.Reference(agent)
	}
	if sess != nil {
		relabelResumedSession(sess, provider.Name(), providerKey, modelName)
		if agent != nil {
			sess.Agent = agentName
		}
		sess.ApprovalMode = runapproval.ToSession(desiredApprovalMode)
		_ = store.Update(context.Background(), sess)
	}
	return providerKey, modelName, agentName
}

func resolveChatRuntimeMCP(preparedMCP *mcpstart.PreparedSelection, agent *agents.Agent, servers string, changed bool, warnings io.Writer, loadMCP mcpstart.ConfigLoader, mcpOverlay *mcp.ConfigOverlay, launch chatSessionLaunch) (*mcpstart.PreparedSelection, *mcp.Manager, error) {
	var err error
	if preparedMCP == nil {
		preparedMCP, err = mcpstart.PrepareSelection(agents.PolicyIdentity(agent), servers, changed, warnings, loadMCP, mcpstart.PrepareOptions{
			Overlay:        mcpOverlay,
			SkipAutoSelect: launch.skipOverlayAutoSelect,
			CarryOverlay:   launch.carryOverlayMCP,
		})
		if err != nil {
			return nil, nil, err
		}
	}
	mcpManager, err := ensureChatMCPManager(preparedMCP, agents.PolicyIdentity(agent), warnings, loadMCP, mcpOverlay)
	return preparedMCP, mcpManager, err
}

// selectChatResumedSession is called only after the fallible setup phases.
func selectChatResumedSession(store session.Store, sess *session.Session) error {
	if sess == nil {
		return nil
	}
	if err := store.SetCurrent(context.Background(), sess.ID); err != nil {
		return fmt.Errorf("select resumed session: %w", err)
	}
	return nil
}

func configureChatTerminalModel(model *chat.Model, agent *agents.Agent) func() {
	model.ConfigureTerminalTitleEnvironment(chat.TerminalTitleEnvironmentFromEnv())
	terminalTitleRestored := false
	restoreTerminalTitle := func() {
		if terminalTitleRestored {
			return
		}
		terminalTitleRestored = true
		model.RestoreTerminalTitle()
	}
	if agent != nil && agent.OutputTool.IsConfigured() {
		model.SetFooterWarning("agent output_tool is ignored in chat; use ask for tool-captured output")
	}
	return restoreTerminalTitle
}
