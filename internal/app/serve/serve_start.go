package serve

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"
	"github.com/term-llm/term-llm/internal/agents"
	appnotify "github.com/term-llm/term-llm/internal/app/notify"
	"github.com/term-llm/term-llm/internal/app/reload"
	"github.com/term-llm/term-llm/internal/app/runtime"
	runapproval "github.com/term-llm/term-llm/internal/app/runtime/approval"
	bootstrap "github.com/term-llm/term-llm/internal/app/runtime/bootstrap"
	"github.com/term-llm/term-llm/internal/app/serve/authorship"
	"github.com/term-llm/term-llm/internal/app/serve/browserauth"
	"github.com/term-llm/term-llm/internal/app/serve/csp"
	"github.com/term-llm/term-llm/internal/app/serve/hubhost"
	"github.com/term-llm/term-llm/internal/app/serve/hubnode"
	appserver "github.com/term-llm/term-llm/internal/app/serve/server"
	serveshell "github.com/term-llm/term-llm/internal/app/serve/shell"
	"github.com/term-llm/term-llm/internal/app/serve/webagents"
	"github.com/term-llm/term-llm/internal/app/serve/widgetweb"
	"github.com/term-llm/term-llm/internal/config"
	"github.com/term-llm/term-llm/internal/linkeddevices"
	"github.com/term-llm/term-llm/internal/restart"
	scratchwire "github.com/term-llm/term-llm/internal/scratch/wire"
	platform "github.com/term-llm/term-llm/internal/serve"
	"github.com/term-llm/term-llm/internal/signal"
	"github.com/term-llm/term-llm/internal/tools"
)

func runServeWith(parentCtx context.Context, deps serveDeps, opts *Options, args []string) error {
	defer closeServeListener(deps.Listener)()
	startup, err := resolveServeStartup(deps.Flags, opts)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContextWithParent(parentCtx)
	defer stop()

	cfg, resolvedApproval, err := loadServeConfigAndApproval(ctx, deps, opts)
	if err != nil {
		return err
	}

	platformNames, err := resolvePlatforms(args, cfg.Serve.Platforms)
	if err != nil {
		return err
	}
	hasJobs := platformContains(platformNames, "jobs")
	hasWeb := platformContains(platformNames, "web")
	hasAPI := platformContains(platformNames, "api")
	hasTelegram := platformContains(platformNames, "telegram")
	browserAuth, bootstrapDisplay, closePasskeys, err := openServePasskeys(deps, opts, startup, cfg.Serve.BasePath, hasWeb && len(platformNames) == 1)
	if err != nil {
		return err
	}
	defer closePasskeys()
	if err := ensureServeWebPush(cfg, hasWeb); err != nil {
		return err
	}
	if err := resolveServeURLs(deps.Flags, opts, cfg, startup.authMode); err != nil {
		return err
	}

	resolvedTitle := strings.TrimSpace(opts.Title)
	if !deps.Flags.Title {
		resolvedTitle = strings.TrimSpace(cfg.Serve.Title)
	}
	cspHost, err := csp.Configure(opts.CSP, cfg.Serve.CSP, opts.PasskeyTrustedProxies)
	if err != nil {
		return err
	}
	locationSharingDisabled := opts.DisableLocationSharing
	if !deps.Flags.DisableLocationSharing {
		locationSharingDisabled = cfg.Serve.DisableLocationSharing
	}

	responseTimeout, err := resolveServeResponseTimeout(deps.Flags.ResponseTimeout, opts.ResponseTimeout, cfg.Serve.ResponseTimeout)
	if err != nil {
		return err
	}

	agent, settings, err := resolveServeAgentSettings(cfg, deps, opts, platformNames, hasWeb || hasAPI || hasTelegram)
	if err != nil {
		return err
	}

	// Shared discovery is catalog-only. Each runner retains its agent selection
	// and owns preload admission/rendering for its engine and workspace.
	agentSkills := ""
	if agent != nil {
		agentSkills = agent.Skills
	}
	effectiveSkillsConfig := runtime.ApplySkillsFlag(&cfg.Skills, agentSkills)
	baseSystemPrompt := settings.SystemPrompt
	skillsSetup := SetupSkills(effectiveSkillsConfig, "", "", deps.Stderr)
	settings.SystemPrompt = InjectSkillsMetadata(baseSystemPrompt, skillsSetup)

	agentName, availableAgentNames, agentPlatformMsgs, err := resolveServeAgentMetadata(cfg, agent, hasWeb)
	if err != nil {
		return err
	}

	store, storeCleanup := runtime.InitSessionStoreWith(cfg, deps.Stderr, deps.SessionStore)
	defer storeCleanup()
	store = withServeSessionLogging(store)
	scratchwire.StartupSweep(cfg, store)

	projectsEnabled, bootstrapProjectID, err := initializeServeProjectRuntime(ctx, deps.Flags, opts, cfg, store, startup.startupDir, hasWeb, deps.Stderr)
	if err != nil {
		return err
	}

	webAgentSettings, err := webagents.Resolve(cfg, agentName, availableAgentNames, projectsEnabled, hasWeb, webDefaultAgentOverride(opts, deps.Flags))
	if err != nil {
		return err
	}

	forceExternalSearch := bootstrap.ResolveForceExternalSearch(cfg, opts.NativeSearch, opts.NoNativeSearch)
	mediaPublisher, err := newServeMediaPublisher()
	if err != nil {
		return fmt.Errorf("initialize media publisher: %w", err)
	}

	toolMap, err := ParseToolMap(opts.ToolMap)
	if err != nil {
		return err
	}

	modelName := bootstrap.ActiveModel(cfg)
	// Approval setup is session-specific: the selected model and agent may
	// have no approval-managed tools even when the server defaults to Auto.
	var approvalErrWriter io.Writer = io.Discard
	if opts.Debug || opts.Verbose {
		approvalErrWriter = deps.Stderr
	}
	// The runner below is built before the server; share one owner pointer.
	agentOwner := &runtime.AgentHostOwner{}
	var s *serveServer
	collaborationController := &serveCollaborativeShellController{manager: func() (*serveShellManager, error) {
		if s == nil {
			return nil, errServeShellClosed
		}
		return s.shellEndpoints.Manager(s.shellSessionExists)
	}}
	runtimeOptions := serveAgentRuntimeOptions{
		flags: *opts, toolsSet: deps.Flags.Tools, maxTurnsSet: deps.Flags.MaxTurns, systemMessageSet: deps.Flags.System, debugRaw: deps.DebugRaw,
		cfg: cfg, store: store, sessionStore: deps.SessionStore, memoryPaths: deps.MemoryPaths, approval: resolvedApproval, approvalErrWriter: approvalErrWriter,
		toolMap: toolMap, mediaPublisher: mediaPublisher, collaborationController: collaborationController,
		hasWeb: hasWeb,
	}
	runtimeOptions.jobsServerURL, runtimeOptions.jobsServerToken = serveJobsToolClientConfig(hasJobs, hasWeb || hasAPI, opts, startup.token)
	agentRuntimeFactory := newServeAgentRuntimeFactory(runtimeOptions, func() *serveServer { return s })

	factory := func(ctx context.Context) (*serveRuntime, error) {
		return agentRuntimeFactory(ctx, serveRuntimeRequest{})
	}
	sessionMgr := newServeSessionManager(opts.SessionTTL, opts.SessionMax, factory)
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		sessionMgr.CloseContext(shutdownCtx)
	}()

	if hasJobs && strings.TrimSpace(opts.Agent) != "" {
		fmt.Fprintln(deps.Stderr, "warning: --agent is ignored for --platform jobs; set llm runner_config.agent_name per job definition")
	}

	platforms, err := prepareServePlatforms(platformNames, cfg, deps.PlatformFactory, opts)
	if err != nil {
		return err
	}
	platformOptions := servePlatformCompositionOptions{
		cfg: cfg, resolved: settings, debugRaw: deps.DebugRaw,
		forceExternalSearch: forceExternalSearch, agentName: agentName,
		platformMessages: agentPlatformMsgs, store: store, agentOwner: agentOwner,
		approval: resolvedApproval, approvalErrWriter: approvalErrWriter,
		sessionStore: deps.SessionStore, memoryPaths: deps.MemoryPaths, newRunner: deps.RunnerFactory,
	}
	waitForShutdown := func(registration *hubnode.Registration, serverStarted *bool) error {
		return runServePlatforms(ctx, stop, deps, opts, platforms, platformOptions, agentRuntimeFactory, s, startup.token, registration, serverStarted)
	}
	if !hasWeb && !hasAPI && !hasJobs {
		return waitForShutdown(nil, nil)
	}

	// This is the only serveServer construction path. Process reload re-execs
	// the serve command, so provider resolution is validated here again before
	// the replacement server can accept live sessions.
	liveClassifier, liveDecisionStore, liveClassifyErr := prepareLiveClassify(cfg)
	if liveClassifyErr != nil {
		return liveClassifyErr
	}
	defer closeLiveDecisionStore(liveDecisionStore)

	widgetsMgr, stopWidgets, widgetsErr := setupServeWidgets(ctx, cfg, hasWeb, opts)
	if widgetsErr != nil {
		return widgetsErr
	}
	defer stopWidgets()

	s = &serveServer{
		agentOwner:  agentOwner,
		browserAuth: browserAuth,
		listener:    deps.Listener,
		cfg: serveServerConfig{
			identityHeader: opts.IdentityHeader, identityNameHeader: opts.IdentityNameHeader, identityEmailHeader: opts.IdentityEmailHeader,
			host:                    opts.Host,
			port:                    opts.Port,
			requireAuth:             startup.requireAuth,
			token:                   startup.token,
			ui:                      hasWeb,
			api:                     hasAPI,
			suppressServerTools:     opts.FilterServerTools,
			verbose:                 opts.Verbose,
			debug:                   opts.Debug,
			debugRaw:                deps.DebugRaw,
			basePath:                opts.BasePath,
			publicURL:               opts.PublicURL,
			jobsServer:              opts.JobsServer,
			uiTitle:                 resolvedTitle,
			locationSharingDisabled: locationSharingDisabled,
			sidebarSessions:         append([]string(nil), startup.sidebarSessions...),
			agentName:               agentName,
			webAgents:               webAgentSettings,
			agentTools:              opts.Tools,
			agentToolsSet:           deps.Flags.Tools,
			corsOrigins:             append([]string(nil), opts.CORSOrigins...),
			filesDir:                resolveFilesDir(opts.FilesDir, cfg),
			writeDirs:               resolveServeWriteDirs(opts.WriteDirs, cfg),
			responseTimeout:         responseTimeout,
			hubURL:                  strings.TrimSpace(opts.HubURL),
			hubNodeID:               strings.TrimSpace(opts.HubNodeID),
			hubNodeName:             strings.TrimSpace(opts.HubNodeName),
		},
		sessionMgr:          sessionMgr,
		cfgRef:              cfg,
		store:               store,
		sessionStore:        deps.SessionStore,
		memoryPaths:         deps.MemoryPaths,
		serveLiveComponent:  serveLiveComponent{liveClassifier: liveClassifier, liveDecisionStore: liveDecisionStore},
		mediaPublisher:      mediaPublisher,
		csp:                 cspHost,
		approvalDefault:     resolvedApproval.Mode,
		projectsEnabled:     projectsEnabled,
		bootstrapProjectID:  bootstrapProjectID,
		startupDir:          startup.startupDir,
		baseSystemPrompt:    baseSystemPrompt,
		skillsSetup:         skillsSetup,
		skillsConfig:        effectiveSkillsConfig,
		runtimeFactory:      agentRuntimeFactory,
		agentRuntimeFactory: agentRuntimeFactory,
		widgetEndpoints:     widgetweb.Endpoints{Manager: widgetsMgr},
		shellEndpoints: serveshell.NewEndpoints(newServeShellManager(opts.SessionTTL, func(sessionID string) bool {
			if store == nil {
				return false
			}
			sess, getErr := store.Get(context.Background(), sessionID)
			return getErr == nil && sess != nil
		})),
	}
	s.installAgentChoices(availableAgentNames)
	return s.runServeHTTP(ctx, deps, opts, startup, resolvedApproval, hasJobs, bootstrapDisplay, modelName, waitForShutdown)
}

// runServeHTTP owns the resources acquired after constructing the server.
// run keeps those resources alive while the other platforms run and while
// normal shutdown drains HTTP. If startup fails after Start, stop HTTP here.
func (s *serveServer) runServeHTTP(ctx context.Context, deps serveDeps, opts *Options, startup serveStartupResolution, approval runapproval.ResolvedMode, hasJobs bool, bootstrapDisplay, modelName string, run func(*hubnode.Registration, *bool) error) error {
	var err error
	cfg := s.cfgRef
	s.authors.Initialize(ctx, s.store)
	if s.linkedDevices, err = linkeddevices.NewServeHost(s.cfg.ui, ctx, s.store, s.cfg.agentName, opts.BasePath, startup.requireAuth || s.browserAuth != nil, s.cfg.nodeLabel(), approval.Mode.String(), cfg, authorship.PairingApprover); err != nil {
		return err
	}
	if s.cfg.ui {
		s.extensions, err = newServeExtensions(opts.ExtensionsDir, opts.ExtensionIDs, deps.Flags.Extensions, opts.DisableExtensions)
		if err != nil {
			return fmt.Errorf("extensions: %w", err)
		}
		defer s.extensions.closeDatabases()
		s.extensions.manager.SetCSPStatus(func() any { return s.csp.Status() })
	}
	if hasJobs {
		s.jobsV2, err = newServeJobsV2Manager(s.currentConfig, opts.JobsWorkers, approval, s.notifyJobsV2RunDone, deps.SessionStore, deps.MemoryPaths, *opts, deps.DebugRaw)
		if err != nil {
			return fmt.Errorf("initialize jobs v2 manager: %w", err)
		}
	}
	s.sessionMgr.onEvict = func(rt *serveRuntime) {
		for _, rid := range rt.getResponseIDs() {
			s.responseToSession.Delete(rid)
		}
	}

	hubURL, hubNodeID := strings.TrimSpace(opts.HubURL), strings.TrimSpace(opts.HubNodeID)
	if err := validateServeHub(opts, startup, hubURL, hubNodeID); err != nil {
		return err
	}

	serverStarted := false
	// Register after dependency cleanup so a failed startup stops HTTP first.
	defer func() {
		if !serverStarted {
			return
		}
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = s.Stop(shutdownCtx)
	}()

	if err := s.Start(); err != nil {
		return err
	}
	serverStarted = true

	registration, err := connectServeHub(ctx, deps.Stderr, opts, startup, hubURL, hubNodeID)
	if err != nil {
		return err
	}
	s.printStartupStatus(deps.Stderr, opts, startup, hasJobs, modelName, bootstrapDisplay)
	return run(registration, &serverStarted)
}

func runServePlatforms(ctx context.Context, stop context.CancelFunc, deps serveDeps, opts *Options, platforms []platform.Platform, options servePlatformCompositionOptions, runtimeFactory func(context.Context, serveRuntimeRequest) (*serveRuntime, error), s *serveServer, token string, registration *hubnode.Registration, serverStarted *bool) error {
	cfg := options.cfg
	var wg sync.WaitGroup
	defer func() {
		stop()
		wg.Wait()
	}()
	for _, p := range platforms {
		platformCtx, startingDone, err := restart.Default.Root(ctx)
		if err != nil {
			return err
		}
		options.flags = *opts
		options.newRuntime = func(ctx context.Context) (*serveRuntime, error) {
			return runtimeFactory(ctx, serveRuntimeRequest{Platform: p.Name()})
		}
		settings := composeServePlatformSettings(options)
		settings.Ready = composeServePlatformReady(startingDone, deps.PlatformReady)
		wg.Add(1)
		go func(p platform.Platform) {
			defer wg.Done()
			defer settings.Ready()
			runPlatformSupervisor(platformCtx, cfg, settings, p, servePlatformInitialRetryDelay, deps.PlatformDelay)
		}(p)
	}

	stopReload, reloadErr := reload.Bind(ctx, "TERM_LLM_SERVE_RELOAD_TOKEN="+token)
	if reloadErr != nil {
		return reloadErr
	}
	defer stopReload()
	shutdownServe(ctx, s, &wg, registration)
	if serverStarted != nil {
		*serverStarted = false
	}

	return nil
}

func loadServeConfigAndApproval(ctx context.Context, deps serveDeps, opts *Options) (*config.Config, runapproval.ResolvedMode, error) {
	cfg, err := loadServeConfig(ctx)
	if err != nil {
		return nil, runapproval.ResolvedMode{}, err
	}
	if opts.AllowProjectSkillTools != nil {
		cfg.Skills.AllowProjectScriptTools = *opts.AllowProjectSkillTools
	}
	runtime.ApplyServeFileTrackingOverride(cfg, opts.EnableFileTracking)
	if deps.ResolveApproval == nil {
		return nil, runapproval.ResolvedMode{}, fmt.Errorf("serve approval resolver is required")
	}
	resolvedApproval, err := deps.ResolveApproval(cfg)
	if err != nil {
		return nil, runapproval.ResolvedMode{}, err
	}
	opts.Approval = resolvedApproval.Mode.String()
	opts.Yolo = resolvedApproval.Mode == tools.ModeYolo
	opts.Auto = resolvedApproval.Mode == tools.ModeAuto
	return cfg, resolvedApproval, nil
}

func openServePasskeys(deps serveDeps, opts *Options, startup serveStartupResolution, startupConfigBasePath string, webOnly bool) (*browserauth.Handler, string, func(), error) {
	if startup.authMode != "passkey" {
		return nil, "", func() {}, nil
	}
	if !webOnly {
		return nil, "", nil, fmt.Errorf("--auth passkey supports serve web only (no additional platforms)")
	}
	if err := validateWebPasskeyConfigPath(deps.Flags.BasePath, startup.passkeyEndpoint, startupConfigBasePath); err != nil {
		return nil, "", nil, err
	}
	handler, display, closePasskeys, err := openWebPasskeys(deps.Stderr, startup.passkeyEndpoint, opts)
	if err != nil {
		return nil, "", nil, err
	}
	return handler, display, func() {
		if err := closePasskeys(); err != nil {
			log.Printf("passkey state close: %v", err)
		}
	}, nil
}

func ensureServeWebPush(cfg *config.Config, hasWeb bool) error {
	if !hasWeb || appnotify.WebPushConfigured(cfg) {
		return nil
	}
	privKey, pubKey, genErr := webpush.GenerateVAPIDKeys()
	if genErr != nil {
		return fmt.Errorf("generate VAPID keys: %w", genErr)
	}
	wpCfg := config.WebPushConfig{
		VAPIDPublicKey:  pubKey,
		VAPIDPrivateKey: privKey,
		Subject:         cfg.Serve.WebPush.Subject,
	}
	if err := config.SetServeWebPushConfig(wpCfg); err != nil {
		return fmt.Errorf("persist VAPID keys: %w (web push requires stable keys across restarts)", err)
	}
	cfg.Serve.WebPush = wpCfg
	log.Println("generated VAPID keys for web push (saved to config)")
	return nil
}

func resolveServeURLs(flags FlagState, opts *Options, cfg *config.Config, authMode string) error {
	var err error
	// Apply config fallback for base-path if not set via flag
	if authMode != "passkey" && !flags.BasePath && cfg.Serve.BasePath != "" {
		opts.BasePath = cfg.Serve.BasePath
	}
	opts.BasePath, err = normalizeBasePath(opts.BasePath)
	if err != nil {
		return err
	}
	if strings.TrimSpace(opts.PublicURL) == "" {
		opts.PublicURL = strings.TrimSpace(os.Getenv("TERM_LLM_SERVE_PUBLIC_URL"))
	}
	opts.PublicURL, err = normalizeServePublicURL(opts.PublicURL)
	if err != nil {
		return fmt.Errorf("invalid serve --public-url: %w", err)
	}
	return nil
}

func resolveServeAgentSettings(cfg *config.Config, deps serveDeps, opts *Options, platformNames []string, loadAgent bool) (*agents.Agent, SessionSettings, error) {
	var agent *agents.Agent
	var err error
	if loadAgent {
		agent, err = runtime.LoadAgent(opts.Agent, cfg)
		if err != nil {
			return nil, SessionSettings{}, err
		}
	}

	agentProvider := ""
	agentModel := ""
	if agent != nil {
		agentProvider = agent.Provider
		agentModel = agent.Model
	}
	if err := bootstrap.ApplyProviderOverridesWithAgent(cfg, cfg.Ask.Provider, cfg.Ask.Model, opts.Provider, agentProvider, agentModel); err != nil {
		return nil, SessionSettings{}, err
	}

	promptProvider, promptModel := activeLLMFlags(cfg)
	settings, err := ResolveSettings(cfg, agent, CLIFlags{
		Provider:       opts.Provider,
		ActiveProvider: promptProvider,
		ActiveModel:    promptModel,
		Tools:          opts.Tools,
		ReadDirs:       opts.ReadDirs,
		WriteDirs:      opts.WriteDirs,
		ShellAllow:     opts.ShellAllow,
		MCP:            opts.MCP,
		SystemMessage:  opts.SystemMessage,
		MaxTurns:       opts.MaxTurns,
		MaxTurnsSet:    deps.Flags.MaxTurns,
		Search:         opts.Search,
		NoSearch:       opts.NoSearch,
		Platform:       singleServeTemplatePlatform(platformNames),
		MemoryPaths:    deps.MemoryPaths,
	}, cfg.Ask.Provider, cfg.Ask.Model, cfg.Ask.Instructions, cfg.Ask.MaxTurns, 50)
	if err != nil {
		return nil, SessionSettings{}, err
	}
	return agent, settings, nil
}

func prepareServePlatforms(names []string, cfg *config.Config, factory servePlatformFactory, opts *Options) ([]platform.Platform, error) {
	platforms, err := composeServePlatforms(names, cfg, factory)
	if err != nil {
		return nil, err
	}

	// Run setup wizard for platforms that need it (or --setup flag).
	for _, p := range platforms {
		if !opts.Setup && !p.NeedsSetup() {
			continue
		}
		if err := p.RunSetup(); err != nil {
			return nil, fmt.Errorf("setup %s: %w", p.Name(), err)
		}
	}
	return platforms, nil
}

func validateServeHub(opts *Options, startup serveStartupResolution, reverseHubURL, reverseHubNodeID string) error {
	if opts.HubConnect != "reverse" {
		if opts.HubRegister {
			return fmt.Errorf("--hub-register requires --hub-connect reverse")
		}
		return nil
	}
	hasCredentials := reverseHubURL != "" && reverseHubNodeID != "" && startup.token != ""
	if opts.HubRegister && (!hasCredentials || startup.hubRegistrationToken == "") {
		return fmt.Errorf("--hub-register requires --hub-url, --hub-node-id, --hub-registration-token, and a bearer --token")
	}
	if !hasCredentials {
		return fmt.Errorf("--hub-connect reverse requires --hub-url, --hub-node-id, and a bearer --token")
	}
	return nil
}

func connectServeHub(ctx context.Context, stderr io.Writer, opts *Options, startup serveStartupResolution, reverseHubURL, reverseHubNodeID string) (*hubnode.Registration, error) {
	var hubRegistration *hubnode.Registration
	if opts.HubRegister {
		var err error
		hubRegistration, err = hubnode.Start(ctx, nil, reverseHubURL, startup.hubRegistrationToken, hubnode.RegisterRequest{
			ID:         reverseHubNodeID,
			Name:       strings.TrimSpace(opts.HubNodeName),
			Connection: "reverse",
			BasePath:   opts.BasePath,
			Token:      startup.token,
		}, nil)
		if err != nil {
			return nil, err
		}
		if hubRegistration.Registered() {
			fmt.Fprintf(stderr, "hub registration: registered %s with %s\n", reverseHubNodeID, reverseHubURL)
		}
	}

	if opts.HubConnect == "reverse" {
		localBase := hubhost.LocalConnectBase(opts.Host, opts.Port)
		go hubhost.RunReverseConnector(ctx, reverseHubURL, reverseHubNodeID, startup.token, localBase, opts.BasePath, hubhost.NewReverseLocalClient())
		fmt.Fprintf(stderr, "hub reverse: connecting %s to %s\n", reverseHubNodeID, reverseHubURL)
	}
	return hubRegistration, nil
}

func (s *serveServer) printStartupStatus(stderr io.Writer, opts *Options, startup serveStartupResolution, hasJobs bool, modelName, bootstrapDisplay string) {
	fmt.Fprintf(stderr, "term-llm serve listening on http://%s\n", net.JoinHostPort(opts.Host, strconv.Itoa(opts.Port)))
	s.logIdentity(stderr)
	if s.browserAuth == nil {
		fmt.Fprintf(stderr, "auth: %s\n", appserver.AuthSummary(startup.requireAuth))
	}
	if startup.authMode == "bearer" {
		switch startup.tokenSource {
		case appserver.TokenSourceGenerated:
			fmt.Fprintf(stderr, "token: %s (auto-generated; export TERM_LLM_SERVE_TOKEN to persist)\n", startup.token)
		case appserver.TokenSourceEnv:
			fmt.Fprintln(stderr, "token: configured via $TERM_LLM_SERVE_TOKEN (redacted)")
		default:
			fmt.Fprintln(stderr, "token: configured via --token (redacted)")
		}
	}
	fmt.Fprintf(stderr, "ui: %v\n", s.cfg.ui)
	if warning := plainHTTPConnectionWarning(s.cfg.ui, opts.Host, opts.PublicURL); warning != "" {
		fmt.Fprintln(stderr, warning)
	}
	if hasJobs {
		fmt.Fprintf(stderr, "jobs workers: %d\n", opts.JobsWorkers)
	}
	if modelName != "" {
		fmt.Fprintf(stderr, "model: %s\n", modelName)
	}
	fmt.Fprintf(stderr, "response timeout: %s\n", humanDuration(s.cfg.responseTimeout))
	if s.browserAuth != nil {
		browserauth.PrintWebStatus(stderr, s.browserAuth, bootstrapDisplay)
	}
}
