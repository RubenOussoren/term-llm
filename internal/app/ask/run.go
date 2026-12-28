package ask

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/term-llm/term-llm/internal/agents"
	appmemory "github.com/term-llm/term-llm/internal/app/memory"
	appruntime "github.com/term-llm/term-llm/internal/app/runtime"
	runapproval "github.com/term-llm/term-llm/internal/app/runtime/approval"
	"github.com/term-llm/term-llm/internal/app/runtime/bootstrap"
	runtimeguardian "github.com/term-llm/term-llm/internal/app/runtime/guardian"
	"github.com/term-llm/term-llm/internal/app/runtime/mcpstart"
	"github.com/term-llm/term-llm/internal/app/runtime/progressive"
	appserve "github.com/term-llm/term-llm/internal/app/serve"
	"github.com/term-llm/term-llm/internal/authoridentity"
	"github.com/term-llm/term-llm/internal/config"
	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/llm/engine"
	"github.com/term-llm/term-llm/internal/mcp"
	"github.com/term-llm/term-llm/internal/modelpolicy"
	runpkg "github.com/term-llm/term-llm/internal/run"
	scratchwire "github.com/term-llm/term-llm/internal/scratch/wire"
	"github.com/term-llm/term-llm/internal/session"
	"github.com/term-llm/term-llm/internal/skills"
	"github.com/term-llm/term-llm/internal/tools"
	"github.com/term-llm/term-llm/internal/tools/sessionrecall"
	"github.com/term-llm/term-llm/internal/ui"
)

func Run(ctx context.Context, args []string, opts Options, deps Dependencies) error {
	user, err := authoridentity.ParseFlag(opts.User, opts.Changed.User)
	if err != nil {
		return err
	}
	// Only parse the positional shortcut when no agent was selected explicitly.
	if opts.Agent == "" {
		opts.Agent, args = appruntime.ExtractAgentFromArgs(args)
	}

	question := strings.Join(args, " ")
	progressiveOpts := progressive.AskOptions{
		Enabled:      opts.Progressive,
		Timeout:      opts.Timeout,
		StopWhen:     progressive.StopWhen(strings.TrimSpace(opts.StopWhen)),
		ContinueWith: opts.ContinueWith,
	}
	if opts.Persistent && opts.Progressive {
		return fmt.Errorf("--persistent requires one root turn, not --progressive")
	}
	if err := progressive.ValidateAskOptions(&progressiveOpts); err != nil {
		return err
	}
	mcpOverlay, err := resolveAskMCPOverlay(opts)
	if err != nil {
		return err
	}
	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	cfg, err := deps.LoadConfig()
	if err != nil {
		return err
	}
	loadMCP := mcpstart.ProxyLoader(cfg, mcpstart.OverlayLoader(mcpOverlay, deps.LoadMCPConfig))
	if deps.ResolveApproval == nil {
		return fmt.Errorf("ask approval resolver is required")
	}
	resolvedApproval, err := deps.ResolveApproval(cfg)
	if err != nil {
		return err
	}
	resolvedYolo := resolvedApproval.Mode == tools.ModeYolo
	opts.Approval = resolvedApproval.Mode.String()
	opts.Yolo = resolvedYolo
	opts.Auto = resolvedApproval.Mode == tools.ModeAuto

	runtimeSessionStore, runtimeMemoryPaths := deps.SessionStore, deps.MemoryPaths
	store, storeCleanup := appruntime.InitSessionStoreWith(cfg, deps.Stderr, runtimeSessionStore)
	defer storeCleanup()
	// Resolve the actual run agent before model, skills, defaults and inputs.
	agent, resumeSession, err := resolveAskRunAgent(ctx, opts, cfg, store)
	if err != nil {
		return err
	}

	preparedMCP, err := prepareAskExplicitMCP(opts, agent, deps.Stderr, loadMCP, mcpOverlay)
	if err != nil {
		return err
	}

	question, err = resolveAskQuestion(question, deps.HasStdin, agent)
	if err != nil {
		return err
	}
	// Apply provider overrides: CLI > agent > config
	askSelected, askPolicy, err := appruntime.SelectRunModel(ctx, cfg, appruntime.ModelSelectionInput{Agent: agent, CmdProvider: cfg.Ask.Provider, CmdModel: cfg.Ask.Model, ProviderFlag: opts.Provider, Fast: opts.Fast})
	if err != nil {
		return err
	}

	if opts.Persistent {
		if err := askPolicy.CheckPersistent(cfg, agents.PolicyIdentity(agent), askSelected.Provider, askSelected.Model); err != nil {
			return err
		}
	}

	bootstrap.InitThemeFromConfig(cfg)

	// Create LLM provider
	provider, err := deps.NewProvider(cfg, opts.Fast)
	if err != nil {
		return err
	}
	engine := appruntime.NewEngine(provider, cfg)
	engine.SetSessionRecords(session.EngineRecords(store))
	defer engine.CloseCodeMode()

	// Set up debug logger if enabled
	debugLogger, err := deps.CreateDebugLogger(cfg)
	if err != nil {
		fmt.Fprintf(deps.Stderr, "warning: %v\n", err)
	}
	if debugLogger != nil {
		engine.SetDebugLogger(debugLogger)
		defer debugLogger.Close()
	}

	// Initialize skills system
	agentSkills := ""
	if agent != nil {
		agentSkills = agent.Skills
	}
	skillsSetup := appserve.SetupSkills(&cfg.Skills, opts.Skills, agentSkills, deps.Stderr)

	// Durable identity must be known before expanding the two refreshable
	// inputs. In particular, includes must not resolve against the launch CWD.
	var deferredInputs *appserve.SessionInputSelection
	if opts.Changed.Resume {
		deferredInputs = &appserve.SessionInputSelection{}
	}
	// Resolve all settings: CLI > agent > config
	promptProvider, promptModel := appruntime.ActiveLLMFlags(cfg)
	settings, err := appserve.ResolveSettings(cfg, agent, appserve.CLIFlags{
		Inputs:           deferredInputs,
		Provider:         opts.Provider,
		ActiveProvider:   promptProvider,
		ActiveModel:      promptModel,
		ToolsSet:         opts.Changed.Tools,
		SystemMessageSet: opts.Changed.System,
		Tools:            opts.Tools,
		ReadDirs:         opts.ReadDirs,
		WriteDirs:        opts.WriteDirs,
		ShellAllow:       opts.ShellAllow,
		MCP:              opts.MCP,
		SystemMessage:    opts.SystemMessage,
		MaxTurns:         opts.MaxTurns,
		MaxTurnsSet:      opts.Changed.MaxTurns,
		MaxOutputTokens:  opts.MaxOutputTokens,
		Search:           opts.Search,
		NoSearch:         opts.NoSearch,
		Files:            opts.Files,
		Platform:         "console",
		MemoryPaths:      runtimeMemoryPaths,
	}, cfg.Ask.Provider, cfg.Ask.Model, cfg.Ask.Instructions, cfg.Ask.MaxTurns, 50)
	if err != nil {
		return err
	}
	settings.PrimaryWorkspace = settings.BaseDir

	// Initialize session store and handle --resume BEFORE tool/MCP initialization
	// so that session settings can override settings.Tools, settings.MCP, etc.
	var spawnRunner *appserve.SpawnAgentRunner
	// userInterrupted is set when the rich renderer handled Ctrl-C itself: the
	// signal context is not cancelled in that case, but the user still asked
	// to stop, so outstanding children are interrupted instead of drained.
	userInterrupted := false
	defer func() { finishAskChildren(ctx, deps.Stderr, spawnRunner, userInterrupted) }()
	// Apply persisted settings and refreshable inputs before tool/MCP setup.
	sess, inputTicket, selectedInputs, promptFrozen, resuming, err := prepareAskResume(ctx, opts, deps.Stderr, cfg, agent, store, &settings, resumeSession)
	if err != nil {
		return err
	}
	defer inputTicket.Fail() // Safe even when no input refresh was needed.
	askPolicy, err = admitResumedAskModel(cfg, opts, sess, agent, askSelected, askPolicy)
	if err != nil {
		return err
	}
	preparedMCP, err = restoreAskMCP(ctx, opts, agent, store, sess, &settings, deps.Stderr, preparedMCP, loadMCP, mcpOverlay)
	if err != nil {
		return err
	}

	preparedInput, err := prepareAuthoredAskInput(ctx, cfg, opts, deps, store, agent, question, user)
	if err != nil {
		return err
	}
	keepStagedInput := false
	defer func() {
		if !keepStagedInput {
			CleanupPreparedInput(preparedInput)
		}
	}()
	settings.AutoTools = AddAutoTools(settings.AutoTools, []core.Message{preparedInput.Message})

	// Resolve session identity before tool wiring captures it.
	sessionID := finalizeAskSessionSettings(&settings, sess, selectedInputs, skillsSetup, cfg, provider, resuming, promptFrozen)

	// Initialize local tools if we have any
	toolMgr, err := settings.SetupToolManager(cfg, engine)
	if err != nil {
		return err
	}
	if toolMgr != nil && toolMgr.ApprovalMgr != nil {
		defer toolMgr.ApprovalMgr.Close()
	}
	spawnRunner, err = configureAskToolManager(ctx, deps.Stderr, opts.Debug, cfg, toolMgr, store, sessionID, resolvedApproval, runtimeSessionStore, runtimeMemoryPaths)
	if err != nil {
		return err
	}
	appserve.WireStaticAgentModelAdmission(cfg, toolMgr, spawnRunner, askPolicy, askSelected)
	outputTool, mcpManager, err := enableAskTools(ctx, opts, deps.Stderr, cfg, engine, toolMgr, provider, agent, preparedMCP, loadMCP, skillsSetup)
	if err != nil {
		return err
	}
	settings.MCP = preparedMCP.Active
	if mcpManager != nil {
		defer mcpManager.StopAll()
	}
	appserve.RegisterSkillToolWithEngine(engine, toolMgr, skillsSetup)
	runpkg.BindSkillMCP(ctx, engine, skillsSetup, mcp.SkillMCPFor(mcpManager))
	settings.SystemPrompt = finalizeAskSkillPrompt(settings.SystemPrompt, skillsSetup, promptFrozen)
	preparedConversation, err := prepareAskConversation(ctx, askSelected, provider, agent, store, sess, sessionID, resuming, opts.Changed.System, settings, preparedMCP.Durable, inputTicket, preparedInput.Message, resolvedApproval.Mode, session.SessionOrigin(opts.SessionOrigin))
	if err != nil {
		return err
	}
	sessionID = preparedConversation.sessionID
	scratchwire.Bind(cfg, store, sessionID, provider, engine, toolMgr)
	scratchwire.StartupSweep(cfg, store)
	ctx = sessionrecall.Bind(ctx, store, sessionID, agents.SessionHistoryIdentity(agent))
	prepared := askPreparedRun{
		conversation: preparedConversation,
		input:        preparedInput,
		resuming:     resuming,
		cfg:          cfg,
		agent:        agent,
		store:        store,
		provider:     provider,
		engine:       engine,
		selection:    askSelected,
		toolMgr:      toolMgr,
		outputTool:   outputTool,
		mcpManager:   mcpManager,
		skillsSetup:  skillsSetup,
	}
	return prepared.run(ctx, opts, deps, progressiveOpts, resolvedApproval, mcpOverlay, loadMCP, &keepStagedInput, &userInterrupted)
}

type askPreparedRun struct {
	conversation preparedAskConversation
	input        PreparedInput
	resuming     bool
	cfg          *config.Config
	agent        *agents.Agent
	store        session.Store
	provider     core.Provider
	engine       *engine.Engine
	selection    appruntime.ModelSelection
	toolMgr      *tools.ToolManager
	outputTool   *tools.SetOutputTool
	mcpManager   *mcp.Manager
	skillsSetup  *skills.Setup
}

// run executes and finalizes the prepared conversation. Run retains ownership
// of the acquired resources and their cleanup order.
func (r *askPreparedRun) run(ctx context.Context, opts Options, deps Dependencies, progressiveOpts progressive.AskOptions, resolvedApproval runapproval.ResolvedMode, mcpOverlay *mcp.ConfigOverlay, loadMCP mcpstart.ConfigLoader, keepStagedInput, userInterrupted *bool) error {
	sess, sessionID, settings := r.conversation.session, r.conversation.sessionID, r.conversation.settings
	cfg, agent, store, provider, engine := r.cfg, r.agent, r.store, r.provider, r.engine
	toolMgr, outputTool, mcpManager, skillsSetup, resuming := r.toolMgr, r.outputTool, r.mcpManager, r.skillsSetup, r.resuming

	messages, instructions := r.conversation.messages, r.conversation.instructions
	persistPrompt, conversationStartedAt := r.conversation.persistPrompt, r.conversation.startedAt
	// Restore exact-file grants from structured parts only. On resume, scan the
	// durable full history as well as the active prepared conversation so grants
	// survive compaction boundaries without trusting text or escaped paths.
	grantAskResumedUploadedFileReads(ctx, store, sess, resuming, toolMgr, messages)

	debugMode := opts.Debug
	req := buildAskRequest(opts, cfg, settings, sessionID, sess, messages, engine, toolMgr, mcpManager, outputTool, debugMode, opts.DebugRaw)

	adapter, jsonEmit, useRichRenderer := setupAskStream(ctx, &opts, deps, cfg, store, &sess, toolMgr)

	// Set up text collection for output capture (output_tool finalization,
	// commit_editmsg, on_complete, or session save).
	var collector *TextCollector
	needsCollector := outputTool != nil || (agent != nil && (agent.Output == "commit_editmsg" || agent.OnComplete != "")) || (store != nil && sess != nil)
	wrapStreamEvents := func(events <-chan ui.StreamEvent) <-chan ui.StreamEvent {
		if !needsCollector || events == nil {
			return events
		}
		collector = &TextCollector{}
		return collector.WrapEvents(events)
	}
	streamEvents := adapter.Events()

	if !useRichRenderer && toolMgr != nil {
		// Non-TUI mode: set up approval UI directly (no tea.Program to pause)
		toolMgr.CodeModePromptBinder = terminalCodeModePromptBinder(nil, nil)
		toolMgr.ApprovalMgr.PromptUIFunc = func(path string, isWrite bool, isShell bool, workDir string) (tools.ApprovalResult, error) {
			if isShell {
				return tools.RunShellApprovalUI(path, workDir)
			}
			return tools.RunFileApprovalUI(path, isWrite)
		}
		toolMgr.ApprovalMgr.WorkspacePromptFunc = tools.RunWorkspaceApprovalUI
	}

	// Save the initial transcript and construct callbacks before streaming.
	turnStartTime := time.Now()
	var compactionUsages compactionUsageCollector
	savedEstimate := askContextEstimate(cfg, sess)
	// An Ask override does not relabel the saved session. Never attach the
	// override's reported window to the original provider/model on disk.
	keepReportedWindow := !resuming || (savedEstimate.Provider == r.selection.Provider && savedEstimate.Model == r.selection.Model)
	compactionHooks := newAskCompactionHooks(cfg, opts, &sess, settings, skillsSetup, &instructions, deps.Stderr, compactionUsages.add)
	persistenceCallbacks, err := PrepareAskPersistenceCallbacks(
		ctx, cfg, store, &sess, engine, &turnStartTime, instructions, persistPrompt,
		resuming, keepReportedWindow, messages, conversationStartedAt, r.input.Message, r.input.Question, compactionHooks,
	)
	if err != nil {
		return err
	}
	// The stored user row references staged input, so it must outlive this run.
	*keepStagedInput = persistenceCallbacks.Persistence != nil
	var outputContext *outputToolContext
	if outputTool != nil {
		outputContext = newOutputToolContext(req)
		persistenceCallbacks.WrapOutputTool(outputContext)
	}
	askPersistence := persistenceCallbacks.Persistence
	responseCompletedCallback := persistenceCallbacks.ResponseCompleted
	turnCompletedCallback := persistenceCallbacks.TurnCompleted
	persistSyntheticUserMessage := persistenceCallbacks.SyntheticUser
	assistantSnapshotCallback := persistenceCallbacks.AssistantSnapshot
	compactionCallback := persistenceCallbacks.Compaction

	var jsonInfo SessionInfo
	if opts.JSON {
		agentName := ""
		if agent != nil {
			agentName = agent.Name
		}
		jsonInfo = SessionInfo{
			SessionID: sessionID,
			Provider:  provider.Name(),
			Model:     bootstrap.ActiveModel(cfg),
			Agent:     agentName,
			Tools:     settings.Tools,
			MCP:       settings.MCP,
			Yolo:      opts.Yolo,
			Search:    settings.Search,
			Resuming:  resuming,
		}
	}

	var parentApprovalMgr *tools.ApprovalManager
	if toolMgr != nil {
		parentApprovalMgr = toolMgr.ApprovalMgr
	}
	askRunner := appserve.NewCmdRunner(cfg, appserve.RunnerOptions{
		Provider:           opts.Provider,
		Fast:               opts.Fast,
		ConfigSet:          true,
		LoadMCPConfig:      loadMCP,
		MCPOverlay:         mcpOverlay,
		ConfigProvider:     cfg.Ask.Provider,
		ConfigModel:        cfg.Ask.Model,
		ConfigInstructions: cfg.Ask.Instructions,
		ConfigMaxTurns:     cfg.Ask.MaxTurns,
		Tools:              settings.Tools,
		ReadDirs:           append([]string(nil), opts.ReadDirs...),
		WriteDirs:          append([]string(nil), opts.WriteDirs...),
		ShellAllow:         append([]string(nil), opts.ShellAllow...),
		MaxTurns:           settings.MaxTurns,
		DefaultMaxTurns:    50,
		Search:             settings.Search,
		NoSearch:           opts.NoSearch,
		NativeSearch:       opts.NativeSearch,
		NoNativeSearch:     opts.NoNativeSearch,
		ApprovalMode:       resolvedApproval.Mode,
		ApprovalModeSet:    true,
		ApprovalSource:     resolvedApproval.Source,
		Debug:              opts.Debug,
		DebugRaw:           opts.DebugRaw,
		ErrWriter:          deps.Stderr,
		Store:              store,
		SessionStore:       deps.SessionStore,
		MemoryPaths:        deps.MemoryPaths,
		ParentApprovalMgr:  parentApprovalMgr,
	})
	includeConfiguredTools := false
	searchEnabled := settings.Search
	forceExternalSearch := req.ForceExternalSearch
	baseRunReq := runpkg.Request{
		Platform:                  runpkg.PlatformConsole,
		AgentName:                 agents.Reference(agent),
		Resume:                    resuming,
		Messages:                  messages,
		Engine:                    engine,
		ProviderInstance:          provider,
		SessionID:                 req.SessionID,
		CacheRoutingID:            req.CacheRoutingID,
		DeferSession:              true,
		DisableRuntimePersistence: true,
		Provider:                  opts.Provider,
		Model:                     bootstrap.ActiveModel(cfg),
		Tools:                     settings.Tools,
		ReadDirs:                  append([]string(nil), opts.ReadDirs...),
		WriteDirs:                 append([]string(nil), opts.WriteDirs...),
		ShellAllow:                append([]string(nil), opts.ShellAllow...),
		MCP:                       settings.MCP,
		MCPExplicit:               opts.Changed.MCP,
		Skills:                    opts.Skills,
		SystemMessage:             instructions,
		MaxTurns:                  settings.MaxTurns,
		MaxTurnsSet:               true,
		MaxOutputTokens:           settings.MaxOutputTokens,
		Search:                    &searchEnabled,
		Debug:                     debugMode,
		DebugRaw:                  opts.DebugRaw,
		ForceExternalSearch:       &forceExternalSearch,
		DisableExternalWebFetch:   opts.NoWebFetch,
		ExtraTools:                append([]core.ToolSpec(nil), req.Tools...),
		IncludeConfiguredTools:    &includeConfiguredTools,
		EnableToolDiscovery:       req.EnableToolDiscovery,
		OnAssistantSnapshot:       assistantSnapshotCallback,
		OnResponseCompleted:       responseCompletedCallback,
		OnTurnCompleted:           turnCompletedCallback,
		OnCompaction:              compactionCallback,
		OnSyntheticUserMessage:    persistSyntheticUserMessage,
		ContextEstimate:           savedEstimate,
	}
	if opts.Persistent {
		baseRunReq.Persistent = core.NewPersistentTurnForContext(ctx)
		if opts.Text && !opts.Porcelain && !opts.JSON {
			fmt.Fprintf(deps.Stderr, "Persistent · stops by %s · turn limit: %d\n", baseRunReq.Persistent.Deadline().Format(time.RFC3339), baseRunReq.MaxTurns)
		}
	}
	applyRunResult := func(result runpkg.Result) {
		if result.ProviderInstance != nil {
			provider = result.ProviderInstance
		}
		if result.Engine == nil {
			return
		}
		engine = result.Engine
		if outputTool == nil {
			return
		}
		tool, _ := result.Engine.Tools().Get(outputTool.Name())
		if captured, ok := tool.(*tools.SetOutputTool); ok {
			outputTool = captured
		}
	}

	var execution askExecutionResult
	if opts.Progressive {
		var captureOutput func(string) error
		if outputTool != nil {
			captureOutput = func(text string) error {
				return EnsureOutputToolCaptured(ctx, provider, engine.Tools(), outputContext.request(), outputTool, text)
			}
		}
		execution, err = (&askProgressiveExecution{
			ctx: ctx, stdout: deps.Stdout, stderr: deps.Stderr, flags: opts, cleanupTimeout: deps.RunnerCleanupTimeout, cfg: cfg, toolMgr: toolMgr, store: store, session: sess, engine: engine,
			runner: askRunner, request: baseRunReq, options: progressiveOpts, applyResult: applyRunResult,
			WrapEvents: wrapStreamEvents, useRichRenderer: useRichRenderer, jsonEmit: jsonEmit, jsonInfo: jsonInfo,
			captureOutput: captureOutput,
		}).run()
	} else {
		streamEvents = wrapStreamEvents(streamEvents)
		execution, err = (&askStreamingExecution{
			ctx: ctx, stdout: deps.Stdout, stderr: deps.Stderr, flags: opts, cleanupTimeout: deps.RunnerCleanupTimeout, cfg: cfg, toolMgr: toolMgr, store: store, session: sess, engine: engine,
			events: streamEvents, adapter: adapter, runner: askRunner, request: baseRunReq,
			applyResult: applyRunResult, persistence: askPersistence, collector: collector,
			turnStart: turnStartTime, jsonEmit: jsonEmit, jsonInfo: jsonInfo, useRichRenderer: useRichRenderer,
		}).run()
	}
	if err != nil {
		return err
	}
	*userInterrupted = execution.interrupted
	if execution.skipFinalization {
		return nil
	}

	return (&askFinalization{
		ctx: ctx, stderr: deps.Stderr, collector: collector, outputTool: outputTool, outputRequest: outputContext.request,
		progressive: opts.Progressive, progressiveResult: execution.progressive, provider: provider, engine: engine,
		store: store, session: sess, agent: agent, json: opts.JSON, jsonEmit: jsonEmit, stats: execution.stats,
		jsonTotalTokens: execution.jsonTotalTokens, jsonFinalPending: execution.jsonFinalPending, compactionUsages: &compactionUsages,
		showStats: opts.ShowStats, config: cfg,
	}).run()

}

func finishAskChildren(ctx context.Context, stderr io.Writer, runner *appserve.SpawnAgentRunner, interrupted bool) {
	if runner == nil {
		return
	}
	ids := runner.OutstandingAgentIDs()
	if ctx.Err() != nil || interrupted {
		if len(ids) > 0 {
			fmt.Fprintf(stderr, "interrupting child agents (resumable): %s\n", strings.Join(ids, ", "))
		}
		appserve.ShutdownSpawnAgentRunner(runner)
		return
	}
	if len(ids) > 0 {
		fmt.Fprintf(stderr, "waiting for child agents: %s\n", strings.Join(ids, ", "))
	}
	if err := runner.Drain(ctx); err != nil {
		appserve.ShutdownSpawnAgentRunner(runner)
	}
}

func admitResumedAskModel(cfg *config.Config, opts Options, sess *session.Session, agent *agents.Agent, askSelected appruntime.ModelSelection, askPolicy modelpolicy.Policy) (modelpolicy.Policy, error) {
	if sess == nil {
		return askPolicy, nil
	}
	// The model was selected above; a resumed session only adds its persisted
	// inherited rules and the rule of the agent it was created for.
	askPolicy = appruntime.ModelPolicyForSession(sess, agent)
	agentName := ""
	if agent != nil {
		agentName = agent.Name
	}
	if opts.Persistent {
		if err := askPolicy.CheckPersistent(cfg, agentName, askSelected.Provider, askSelected.Model); err != nil {
			return askPolicy, err
		}
	}
	if err := askPolicy.CheckWithConfig(cfg, agentName, askSelected.Provider, askSelected.Model); err != nil {
		return askPolicy, err
	}
	return askPolicy, nil
}

func prepareAuthoredAskInput(ctx context.Context, cfg *config.Config, opts Options, deps Dependencies, store session.Store, agent *agents.Agent, question, user string) (PreparedInput, error) {
	defaultQuestion := ""
	if agent != nil {
		defaultQuestion = agent.DefaultPrompt
	}
	askInputCfg, err := ApplyInlineMaxBytesOverride(cfg.Ask, opts.InlineMaxBytes)
	if err != nil {
		return PreparedInput{}, err
	}
	preparedInput, err := PrepareInput(question, opts.Files, deps.Stdin, deps.HasStdin, askInputCfg, defaultQuestion)
	if err != nil {
		return PreparedInput{}, err
	}
	if err := authoridentity.Stamp(ctx, store, &preparedInput.Message, user); err != nil {
		CleanupPreparedInput(preparedInput)
		return PreparedInput{}, err
	}
	return preparedInput, nil
}

func resolveAskQuestion(question string, hasStdin bool, agent *agents.Agent) (string, error) {
	if question != "" || hasStdin {
		return question, nil
	}
	if agent == nil {
		return "", fmt.Errorf("question required (or use @agent with a default prompt)")
	}
	if agent.DefaultPrompt == "" {
		return "", fmt.Errorf("agent %q has no default prompt; provide a question", agent.Name)
	}
	return agent.DefaultPrompt, nil
}

func enableAskTools(ctx context.Context, opts Options, stderr io.Writer, cfg *config.Config, engine *engine.Engine, toolMgr *tools.ToolManager, provider core.Provider, agent *agents.Agent, preparedMCP *mcpstart.PreparedSelection, loadMCP mcpstart.ConfigLoader, skillsSetup *skills.Setup) (*tools.SetOutputTool, *mcp.Manager, error) {
	var outputTool *tools.SetOutputTool

	if agent != nil && agent.OutputTool.IsConfigured() {
		outputTool = appruntime.RegisterAgentOutputTool(agent.OutputTool, toolMgr, engine)
	}

	mcpOpts := mcpstart.MCPOptions{
		ImplicitSelection: !opts.Changed.MCP,
		PolicyIdentity:    agents.PolicyIdentity(agent),
		Provider:          provider,
		YoloMode:          opts.Yolo,
		ToolDiscovery:     cfg.ToolDiscovery,
		LoadConfig:        loadMCP,
	}
	if providerCfg := cfg.GetActiveProviderConfig(); providerCfg != nil {
		mcpOpts.Model = providerCfg.Model
	}
	mcpManager, err := preparedMCP.EnableWithSkills(ctx, engine, stderr, mcpOpts, skillsSetup != nil && provider.Capabilities().ToolCalls)
	return outputTool, mcpManager, err
}

func setupAskStream(ctx context.Context, opts *Options, deps Dependencies, cfg *config.Config, store session.Store, sess **session.Session, toolMgr *tools.ToolManager) (*ui.StreamAdapter, *JSONEmitter, bool) {
	// Check if we're in a TTY and can use terminal markdown rendering
	if opts.Porcelain {
		opts.Text = true
	}
	if opts.JSON {
		opts.Text = true
		opts.Porcelain = false
	}
	useRichRenderer := !opts.Text && !opts.DebugRaw && deps.Interactive()
	var jsonEmit *JSONEmitter
	if opts.JSON {
		jsonEmit = NewJSONEmitter(deps.Stdout)
	}

	// Create stream adapter for unified event handling with proper buffering
	adapter := ui.NewStreamAdapter(ui.DefaultStreamBufferSize)
	if current := *sess; current != nil {
		adapter.Stats().SeedTotals(current.InputTokens, current.OutputTokens, current.CachedInputTokens, current.CacheWriteTokens, current.ToolCalls, current.LLMTurns+current.CompactionCount)
	}
	adapter.Stats().SetModel(bootstrap.ActiveModel(cfg))
	if !opts.Progressive && toolMgr != nil {
		toolMgr.ApprovalMgr.GuardianEventFunc = func(event tools.GuardianEvent) {
			if !event.Usage.BillableCountersZero() && store != nil && *sess != nil {
				appruntime.RecordStoreHelperUsage(context.Background(), store, (*sess).ID, event.Model, session.ModelUsageGuardian, event.Usage)
			}
			adapter.EmitGuardian(ctx, event)
		}
	}

	return adapter, jsonEmit, useRichRenderer
}

func configureAskToolManager(ctx context.Context, stderr io.Writer, debug bool, cfg *config.Config, toolMgr *tools.ToolManager, store session.Store, sessionID string, approval runapproval.ResolvedMode, sessionStore appruntime.SessionStoreOverrides, paths appmemory.Paths) (*appserve.SpawnAgentRunner, error) {
	if toolMgr == nil {
		return nil, nil
	}
	toolMgr.Registry.SetPlanStore(store)
	if err := toolMgr.ConfigureWorkspacePersistence(ctx, store, sessionID); err != nil {
		return nil, err
	}
	if err := runtimeguardian.ApplyResolvedMode(cfg, toolMgr.ApprovalMgr, approval, runapproval.RuntimeOptions{}); err != nil {
		return nil, err
	}
	runapproval.Report(stderr, debug, approval, toolMgr.ApprovalMgr)
	// PromptFunc is set in ask.StreamWithRenderer to use bubbletea UI.
	// Wire spawn_agent runner with session tracking.
	return appserve.WireSpawnAgentRunnerWithInputs(cfg, toolMgr, approval.Mode == tools.ModeYolo, store, sessionID, 0, sessionStore, paths)
}

// Restoring exact-file grants must use structured parts from both the durable
// history (including messages beyond compaction) and the active conversation.
func grantAskResumedUploadedFileReads(ctx context.Context, store session.Store, sess *session.Session, resuming bool, toolMgr *tools.ToolManager, messages []core.Message) {
	if resuming && store != nil && sess != nil {
		if rows, err := store.GetMessages(ctx, sess.ID, 0, 0); err == nil {
			history := make([]core.Message, 0, len(rows))
			for i := range rows {
				history = append(history, rows[i].ToLLMMessage())
			}
			GrantUploadedFileReads(toolMgr, history)
		}
	}
	GrantUploadedFileReads(toolMgr, messages)
}

func progressiveOutputText(result progressive.RunResult) string {
	return progressive.OutputText(result)
}
