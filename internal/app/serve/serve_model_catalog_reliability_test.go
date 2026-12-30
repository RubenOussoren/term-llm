package serve

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/term-llm/term-llm/internal/config"
	"github.com/term-llm/term-llm/internal/credentials"
	"github.com/term-llm/term-llm/internal/llm"
	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/llm/mockprovider"
	"github.com/term-llm/term-llm/internal/testutil/must"
	"github.com/term-llm/term-llm/internal/testutil/webtest"
)

func isolateModelAuthEnv(t *testing.T) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", root+"/config")
	t.Setenv("XDG_DATA_HOME", root+"/data")
	t.Setenv("XDG_CACHE_HOME", root+"/cache")
}

func TestSignedOutAndExpiredOAuthProvidersListWithoutLogin(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T)
		model string
	}{
		{name: "chatgpt", model: "gpt-6.1-sol"},
		{name: "grok", model: "grok-4.6"},
		{name: "copilot", model: "gpt-5.5"},
		{
			name:  "copilot",
			model: "gpt-5.5",
			setup: func(t *testing.T) {
				must.NoErr(t, credentials.SaveCopilotCredentials(&credentials.CopilotCredentials{
					AccessToken: "expired",
					ExpiresAt:   1,
				}))
			},
		},
	} {
		label := tc.name + "/missing"
		if tc.setup != nil {
			label = tc.name + "/expired"
		}
		t.Run(label, func(t *testing.T) {
			isolateModelAuthEnv(t)
			if tc.setup != nil {
				tc.setup(t)
			}
			cfg := &config.Config{Providers: map[string]config.ProviderConfig{
				tc.name: {Model: tc.model},
			}}
			s := &serveServer{cfgRef: cfg, shutdownCh: make(chan struct{})}

			if _, _, err := s.getModelsProvider(t.Context(), tc.name); !errors.Is(err, llm.ErrSignInRequired) {
				t.Fatalf("getModelsProvider(%q) err = %v, want ErrSignInRequired", tc.name, err)
			}

			// fallback=true returns local discovery models without error and caches nothing.
			models, effective, err := s.listModels(t.Context(), tc.name, true)
			must.NoErr(t, err, "listModels fallback=true")
			if effective != tc.name {
				t.Fatalf("effective = %q, want %q", effective, tc.name)
			}
			wantLocal := llm.LocalDiscoveryModels(cfg, tc.name)
			if len(models) != len(wantLocal) || !slices.ContainsFunc(models, func(m core.ModelInfo) bool { return m.ID == tc.model }) {
				t.Fatalf("models = %+v, want local discovery including %q", models, tc.model)
			}

			// fallback=false returns no rows and no error.
			noFallback, effective, err := s.listModels(t.Context(), tc.name, false)
			must.NoErr(t, err, "listModels fallback=false")
			if effective != tc.name || len(noFallback) != 0 {
				t.Fatalf("fallback=false = (%+v, %q), want empty for %q", noFallback, effective, tc.name)
			}

			if len(s.modelsProviders) != 0 {
				t.Fatalf("signed-out listing cached provider: %+v", s.modelsProviders)
			}
			if cached, fresh := s.modelsCache.Snapshot(tc.name, time.Now()); fresh || len(cached) != 0 {
				t.Fatalf("signed-out listing cached rows: %+v, fresh=%v", cached, fresh)
			}
		})
	}
}

func TestSigningInAfterSignedOutListingWorksWithoutRestart(t *testing.T) {
	isolateModelAuthEnv(t)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `{"models":[{"slug":"gpt-live-after-signin","visibility":"list","supported_in_api":true}]}`)
	}))
	defer api.Close()

	cfg := &config.Config{Providers: map[string]config.ProviderConfig{
		"chatgpt": {BaseURL: api.URL, Model: "gpt-6.1-sol"},
	}}
	s := &serveServer{cfgRef: cfg, shutdownCh: make(chan struct{})}

	// Listing while signed out falls back locally without caching provider or rows.
	before, _, err := s.listModels(t.Context(), "chatgpt", true)
	must.NoErr(t, err, "signed-out listing")
	if slices.ContainsFunc(before, func(m core.ModelInfo) bool { return m.ID == "gpt-live-after-signin" }) {
		t.Fatalf("unexpected live model while signed out: %+v", before)
	}
	empty, _, err := s.listModels(t.Context(), "chatgpt", false)
	must.NoErr(t, err, "signed-out fallback=false")
	if len(empty) != 0 {
		t.Fatalf("signed-out fallback=false = %+v, want empty", empty)
	}

	// Sign in on disk while the same serveServer keeps running.
	must.NoErr(t, credentials.SaveChatGPTCredentials(&credentials.ChatGPTCredentials{
		AccessToken: "live-token",
		AccountID:   "acct-live",
		ExpiresAt:   time.Now().Add(time.Hour).Unix(),
	}))

	after, name, err := s.listModels(t.Context(), "chatgpt", false)
	must.NoErr(t, err, "post-signin listing")
	if name != "chatgpt" || !slices.ContainsFunc(after, func(m core.ModelInfo) bool { return m.ID == "gpt-live-after-signin" }) {
		t.Fatalf("post-signin models = %+v (provider=%q), want gpt-live-after-signin", after, name)
	}
}

type freshnessLister struct {
	core.Provider
	mu      sync.Mutex
	rows    []core.ModelInfo
	current bool
	err     error
	calls   atomic.Int32
	release chan struct{}
	cleaned atomic.Int32
}

func (l *freshnessLister) ListModels(ctx context.Context) ([]core.ModelInfo, error) {
	rows, _, err := l.ListModelsWithFreshness(ctx)
	return rows, err
}

func (l *freshnessLister) ListModelsWithFreshness(ctx context.Context) ([]core.ModelInfo, bool, error) {
	l.calls.Add(1)
	if l.release != nil {
		select {
		case <-l.release:
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.rows, l.current, l.err
}

func (l *freshnessLister) CleanupMCP() {
	l.cleaned.Add(1)
}

func TestSlowProviderConstructionDoesNotBlockAnotherAndSharesSameProvider(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		releaseSlow := make(chan struct{})
		var slowBuilds atomic.Int32
		slowProvider := &freshnessLister{
			Provider: mockprovider.NewMockProvider("slow"),
			rows:     []core.ModelInfo{{ID: "slow-model"}},
			current:  true,
		}
		fastProvider := &freshnessLister{
			Provider: mockprovider.NewMockProvider("fast"),
			rows:     []core.ModelInfo{{ID: "fast-model"}},
			current:  true,
		}
		s := &serveServer{
			cfgRef:     mentionTestConfig("slow", "fast"),
			shutdownCh: make(chan struct{}),
			newModelsProvider: func(_ *config.Config, name, _ string) (core.Provider, error) {
				if name == "slow" {
					slowBuilds.Add(1)
					<-releaseSlow
					return slowProvider, nil
				}
				return fastProvider, nil
			},
		}

		// Start two concurrent listings for the slow provider.
		var wg sync.WaitGroup
		slowResults := make([][]core.ModelInfo, 2)
		slowErrs := make([]error, 2)
		for i := range slowResults {
			wg.Go(func() {
				slowResults[i], _, slowErrs[i] = s.listModels(t.Context(), "slow", false)
			})
		}
		synctest.Wait()

		// Listing another provider must succeed immediately without waiting for slow construction.
		fastModels, _, err := s.listModels(t.Context(), "fast", false)
		must.NoErr(t, err, "fast listing while slow builds")
		if len(fastModels) != 1 || fastModels[0].ID != "fast-model" {
			t.Fatalf("fast models = %+v, want [fast-model]", fastModels)
		}
		// cachedMentionModels must read the cache without blocking on slow construction.
		if cached := s.cachedMentionModels("fast", time.Now()); len(cached) != 1 || cached[0].ID != "fast-model" {
			t.Fatalf("cachedMentionModels(fast) = %+v, want [fast-model]", cached)
		}

		// A caller waiting on slow construction whose context ends must return promptly.
		cancelCtx, cancel := context.WithCancel(t.Context())
		cancelErrCh := make(chan error, 1)
		go func() {
			_, _, err := s.getModelsProvider(cancelCtx, "slow")
			cancelErrCh <- err
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		if err := <-cancelErrCh; !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled getModelsProvider err = %v, want context.Canceled", err)
		}

		close(releaseSlow)
		wg.Wait()

		if got := slowBuilds.Load(); got != 1 {
			t.Fatalf("slow provider constructed %d times, want 1", got)
		}
		if got := slowProvider.calls.Load(); got != 1 {
			t.Fatalf("slow ListModels calls = %d, want 1", got)
		}
		for i, rows := range slowResults {
			must.NoErr(t, slowErrs[i])
			if len(rows) != 1 || rows[0].ID != "slow-model" {
				t.Fatalf("slow caller %d = %+v, want [slow-model]", i, rows)
			}
		}
	})
}

func TestShutdownDuringProviderConstructionCleansUpAndDoesNotRetain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		built := &freshnessLister{Provider: mockprovider.NewMockProvider("slow")}
		s := &serveServer{
			cfgRef:     mentionTestConfig("slow"),
			shutdownCh: make(chan struct{}),
			newModelsProvider: func(*config.Config, string, string) (core.Provider, error) {
				<-release
				return built, nil
			},
		}

		errCh := make(chan error, 1)
		go func() {
			_, _, err := s.getModelsProvider(t.Context(), "slow")
			errCh <- err
		}()
		synctest.Wait()

		close(s.shutdownCh)
		drainDone := make(chan error, 1)
		go func() { drainDone <- s.closeModelCatalog(t.Context()) }()
		synctest.Wait()

		if err := <-errCh; !errors.Is(err, context.Canceled) {
			t.Fatalf("getModelsProvider on shutdown err = %v, want context.Canceled", err)
		}
		close(release)
		synctest.Wait()
		must.NoErr(t, <-drainDone)

		if got := built.cleaned.Load(); got != 1 {
			t.Fatalf("CleanupMCP calls = %d, want 1", got)
		}
		s.modelsMu.Lock()
		retained := len(s.modelsProviders)
		s.modelsMu.Unlock()
		if retained != 0 {
			t.Fatalf("retained %d providers after shutdown, want 0", retained)
		}
	})
}

func TestFailedAndOutdatedModelRefreshesKeepLastListAndRetryAfter30s(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		provider := &freshnessLister{
			Provider: mockprovider.NewMockProvider("chatgpt"),
			rows:     []core.ModelInfo{{ID: "live-1"}},
			current:  true,
		}
		s := &serveServer{
			cfgRef:          &config.Config{Providers: map[string]config.ProviderConfig{"chatgpt": {}}},
			modelsProviders: map[string]core.Provider{"chatgpt": provider},
			shutdownCh:      make(chan struct{}),
		}

		got, _, err := s.listModels(t.Context(), "chatgpt", true)
		must.NoErr(t, err, "initial listing")
		if len(got) != 1 || got[0].ID != "live-1" {
			t.Fatalf("initial models = %+v", got)
		}

		// After 15m expiry, a failed refresh keeps live-1.
		time.Sleep(16 * time.Minute)
		provider.mu.Lock()
		provider.err = errors.New("upstream unavailable")
		provider.mu.Unlock()

		got, _, err = s.listModels(t.Context(), "chatgpt", true)
		must.NoErr(t, err, "failed refresh")
		if len(got) != 1 || got[0].ID != "live-1" {
			t.Fatalf("after failed refresh = %+v, want [live-1]", got)
		}

		// A not-current response does not replace live-1 and retries after 30s.
		provider.mu.Lock()
		provider.err = nil
		provider.rows = []core.ModelInfo{{ID: "built-in"}}
		provider.current = false
		provider.mu.Unlock()

		got, _, err = s.listModels(t.Context(), "chatgpt", true)
		must.NoErr(t, err, "not-current refresh")
		if len(got) != 1 || got[0].ID != "live-1" {
			t.Fatalf("after not-current refresh = %+v, want [live-1]", got)
		}
		callsAfterOutdated := provider.calls.Load()

		time.Sleep(29 * time.Second)
		got, _, err = s.listModels(t.Context(), "chatgpt", true)
		must.NoErr(t, err)
		if provider.calls.Load() != callsAfterOutdated || got[0].ID != "live-1" {
			t.Fatalf("retried too early: calls=%d (want %d), got=%+v", provider.calls.Load(), callsAfterOutdated, got)
		}

		time.Sleep(2 * time.Second)
		provider.mu.Lock()
		provider.rows = []core.ModelInfo{{ID: "live-2"}}
		provider.current = true
		provider.mu.Unlock()

		got, _, err = s.listModels(t.Context(), "chatgpt", true)
		must.NoErr(t, err, "recovery listing")
		if len(got) != 1 || got[0].ID != "live-2" || provider.calls.Load() != callsAfterOutdated+1 {
			t.Fatalf("after 30s recovery = %+v, calls=%d", got, provider.calls.Load())
		}
	})
}

func TestConcurrentListingsShareOneRequestAndSurviveFirstCallerCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		provider := &freshnessLister{
			Provider: mockprovider.NewMockProvider("chatgpt"),
			rows:     []core.ModelInfo{{ID: "live-shared", ReasoningEfforts: []string{"low"}}},
			current:  true,
			release:  release,
		}
		s := &serveServer{
			cfgRef:          &config.Config{Providers: map[string]config.ProviderConfig{"chatgpt": {}}},
			modelsProviders: map[string]core.Provider{"chatgpt": provider},
			shutdownCh:      make(chan struct{}),
		}

		abandoned, abandon := context.WithCancel(t.Context())
		firstDone := make(chan struct{})
		go func() {
			_, _, _ = s.listModels(abandoned, "chatgpt", false)
			close(firstDone)
		}()
		synctest.Wait()

		var wg sync.WaitGroup
		results := make([][]core.ModelInfo, 3)
		for i := range results {
			wg.Go(func() {
				var err error
				results[i], _, err = s.listModels(t.Context(), "chatgpt", false)
				must.NoErr(t, err)
			})
		}
		synctest.Wait()

		abandon()
		synctest.Wait()
		<-firstDone

		close(release)
		wg.Wait()

		if calls := provider.calls.Load(); calls != 1 {
			t.Fatalf("listed %d times, want 1", calls)
		}
		for i, rows := range results {
			if len(rows) != 1 || rows[0].ID != "live-shared" {
				t.Fatalf("caller %d got %+v, want [live-shared]", i, rows)
			}
		}
	})
}

type ignoreCancelLister struct {
	core.Provider
	release chan struct{}
}

func (l *ignoreCancelLister) ListModels(context.Context) ([]core.ModelInfo, error) {
	<-l.release
	return []core.ModelInfo{{ID: "late-after-shutdown"}}, nil
}

func TestListingFinishingAfterShutdownIsNotCached(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		s := &serveServer{
			cfgRef:          mentionTestConfig("corp"),
			modelsProviders: map[string]core.Provider{"corp": &ignoreCancelLister{Provider: mockprovider.NewMockProvider("corp"), release: release}},
			shutdownCh:      make(chan struct{}),
		}

		done := make(chan struct{})
		go func() {
			_, _, _ = s.listModels(t.Context(), "corp", false)
			close(done)
		}()
		synctest.Wait()

		close(s.shutdownCh)
		drainDone := make(chan error, 1)
		go func() { drainDone <- s.closeModelCatalog(t.Context()) }()
		synctest.Wait()
		<-done

		// Let the lister finish after shutdown; its rows must never be cached.
		close(release)
		synctest.Wait()
		must.NoErr(t, <-drainDone)

		if got, fresh := s.modelsCache.Snapshot("corp", time.Now()); fresh || len(got) != 0 {
			t.Fatalf("late listing populated cache after shutdown: %+v, fresh=%v", got, fresh)
		}
	})
}

func TestSharedListingRespects15SecondTimeoutAndKeepsLastRows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		provider := &freshnessLister{
			Provider: mockprovider.NewMockProvider("corp"),
			rows:     []core.ModelInfo{{ID: "before-hang"}},
			current:  true,
		}
		s := &serveServer{
			cfgRef:          mentionTestConfig("corp"),
			modelsProviders: map[string]core.Provider{"corp": provider},
			shutdownCh:      make(chan struct{}),
		}

		got, _, err := s.listModels(t.Context(), "corp", false)
		must.NoErr(t, err)
		if len(got) != 1 || got[0].ID != "before-hang" {
			t.Fatalf("initial models = %+v", got)
		}

		// Expire the cache, then hang upstream until its context times out.
		time.Sleep(16 * time.Minute)
		provider.release = release

		start := time.Now()
		got, _, err = s.listModels(t.Context(), "corp", false)
		elapsed := time.Since(start)
		must.NoErr(t, err)
		if elapsed != 15*time.Second {
			t.Fatalf("elapsed = %v, want 15s timeout", elapsed)
		}
		if len(got) != 1 || got[0].ID != "before-hang" {
			t.Fatalf("after 15s timeout = %+v, want [before-hang]", got)
		}
	})
}

type overlapCheckingLister struct {
	core.Provider
	release           chan struct{}
	inList            atomic.Bool
	cleaned           atomic.Int32
	cleanupDuringList atomic.Bool
}

func (l *overlapCheckingLister) ListModels(context.Context) ([]core.ModelInfo, error) {
	l.inList.Store(true)
	defer l.inList.Store(false)
	<-l.release
	return []core.ModelInfo{{ID: "late"}}, nil
}

func (l *overlapCheckingLister) CleanupMCP() {
	if l.inList.Load() {
		l.cleanupDuringList.Store(true)
	}
	l.cleaned.Add(1)
}

func TestShutdownWaitsForDetachedListingBeforeCleanupMCP(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		provider := &overlapCheckingLister{
			Provider: mockprovider.NewMockProvider("corp"),
			release:  release,
		}
		s := &serveServer{
			cfgRef:          mentionTestConfig("corp"),
			modelsProviders: map[string]core.Provider{"corp": provider},
			shutdownCh:      make(chan struct{}),
		}

		callerDone := make(chan struct{})
		go func() {
			_, _, _ = s.listModels(t.Context(), "corp", false)
			close(callerDone)
		}()
		synctest.Wait()

		close(s.shutdownCh)
		drainDone := make(chan error, 1)
		go func() { drainDone <- s.closeModelCatalog(t.Context()) }()
		synctest.Wait()

		// Caller returned promptly on shutdown, while CleanupMCP must wait for
		// the detached listing goroutine to exit.
		<-callerDone
		if got := provider.cleaned.Load(); got != 0 {
			t.Fatalf("CleanupMCP ran %d times while ListModels was still active", got)
		}
		select {
		case err := <-drainDone:
			t.Fatalf("closeModelCatalog returned before detached listing exited: %v", err)
		default:
		}

		close(release)
		synctest.Wait()

		must.NoErr(t, <-drainDone)
		if provider.cleanupDuringList.Load() {
			t.Fatal("CleanupMCP overlapped in-flight ListModels")
		}
		if got := provider.cleaned.Load(); got != 1 {
			t.Fatalf("CleanupMCP calls = %d, want 1", got)
		}
		if cached, fresh := s.modelsCache.Snapshot("corp", time.Now()); fresh || len(cached) != 0 {
			t.Fatalf("cache populated at shutdown: %+v, fresh=%v", cached, fresh)
		}
	})
}

func TestCloseModelCatalogDeadlineDefersCleanupUntilWorkersExit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		releaseList := make(chan struct{})
		releaseBuild := make(chan struct{})
		existing := &overlapCheckingLister{
			Provider: mockprovider.NewMockProvider("existing"),
			release:  releaseList,
		}
		lateBuilt := &freshnessLister{Provider: mockprovider.NewMockProvider("building")}
		s := &serveServer{
			cfgRef:          mentionTestConfig("existing", "building"),
			modelsProviders: map[string]core.Provider{"existing": existing},
			shutdownCh:      make(chan struct{}),
			newModelsProvider: func(*config.Config, string, string) (core.Provider, error) {
				<-releaseBuild
				return lateBuilt, nil
			},
		}

		go func() { _, _, _ = s.listModels(t.Context(), "existing", false) }()
		go func() { _, _, _ = s.getModelsProvider(t.Context(), "building") }()
		synctest.Wait()

		close(s.shutdownCh)
		drainCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		start := time.Now()
		err := s.closeModelCatalog(drainCtx)
		elapsed := time.Since(start)
		if !errors.Is(err, context.DeadlineExceeded) || elapsed != 5*time.Second {
			t.Fatalf("closeModelCatalog = %v in %v, want DeadlineExceeded in 5s", err, elapsed)
		}
		// At deadline expiry, cleanup must NOT overlap the stuck listing or build.
		if got := existing.cleaned.Load(); got != 0 {
			t.Fatalf("existing CleanupMCP ran %d times before stuck listing exited", got)
		}
		if got := lateBuilt.cleaned.Load(); got != 0 {
			t.Fatalf("late-built CleanupMCP ran %d times before build exited", got)
		}

		// Releasing only the listing still waits for the in-flight construction.
		close(releaseList)
		synctest.Wait()
		if got := existing.cleaned.Load(); got != 0 {
			t.Fatalf("existing CleanupMCP ran %d times while construction was still active", got)
		}

		// Once all detached work exits, cleanup runs exactly once for each provider.
		close(releaseBuild)
		synctest.Wait()

		if existing.cleanupDuringList.Load() {
			t.Fatal("CleanupMCP overlapped in-flight ListModels")
		}
		if got := existing.cleaned.Load(); got != 1 {
			t.Fatalf("existing CleanupMCP after drain = %d, want 1", got)
		}
		if got := lateBuilt.cleaned.Load(); got != 1 {
			t.Fatalf("late-built CleanupMCP = %d, want 1", got)
		}
		s.modelsMu.Lock()
		retained := len(s.modelsProviders)
		s.modelsMu.Unlock()
		if retained != 0 {
			t.Fatalf("retained %d providers after shutdown, want 0", retained)
		}
	})
}

func TestCloseModelCatalogCleansProviderRetainedDuringDrainOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		releaseBuild := make(chan struct{})
		built := &freshnessLister{Provider: mockprovider.NewMockProvider("building")}
		s := &serveServer{
			cfgRef:     mentionTestConfig("building"),
			shutdownCh: make(chan struct{}),
			newModelsProvider: func(*config.Config, string, string) (core.Provider, error) {
				<-releaseBuild
				return built, nil
			},
		}

		callerDone := make(chan struct{})
		go func() {
			_, _, _ = s.getModelsProvider(t.Context(), "building")
			close(callerDone)
		}()
		synctest.Wait()

		// Close the catalog without closing shutdownCh so the in-flight
		// construction retains its provider in modelsProviders before ending.
		drainDone := make(chan error, 1)
		go func() { drainDone <- s.closeModelCatalog(t.Context()) }()
		synctest.Wait()

		if got := built.cleaned.Load(); got != 0 {
			t.Fatalf("CleanupMCP ran %d times before construction finished", got)
		}
		close(releaseBuild)
		synctest.Wait()

		<-callerDone
		must.NoErr(t, <-drainDone)
		if got := built.cleaned.Load(); got != 1 {
			t.Fatalf("CleanupMCP calls = %d, want 1", got)
		}
		s.modelsMu.Lock()
		retained := len(s.modelsProviders)
		s.modelsMu.Unlock()
		if retained != 0 {
			t.Fatalf("retained %d providers after drain, want 0", retained)
		}
	})
}

func TestHandleModelsRecoversPanicsWithoutCrashingOrLeakingStack(t *testing.T) {
	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	var shouldPanic atomic.Bool
	shouldPanic.Store(true)
	goodProvider := &freshnessLister{
		Provider: mockprovider.NewMockProvider("corp"),
		rows:     []core.ModelInfo{{ID: "recovered-model"}},
		current:  true,
	}
	s := &serveServer{
		cfgRef:     mentionTestConfig("corp"),
		shutdownCh: make(chan struct{}),
		newModelsProvider: func(*config.Config, string, string) (core.Provider, error) {
			if shouldPanic.Load() {
				panic("internal-secret-boom")
			}
			return goodProvider, nil
		},
	}

	rr := webtest.Serve(s.handleModels, httptest.NewRequest(http.MethodGet, "/v1/models?provider=corp", nil))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rr.Code, rr.Body.String())
	}
	body := rr.Body.String()
	if strings.Contains(body, "goroutine ") || strings.Contains(body, "internal-secret-boom") {
		t.Fatalf("HTTP error leaked stack or panic detail: %s", body)
	}
	if !strings.Contains(logBuf.String(), "internal-secret-boom") || !strings.Contains(logBuf.String(), "goroutine ") {
		t.Fatalf("log missing panic or stack: %q", logBuf.String())
	}

	// Retry succeeds once the constructor stops panicking.
	shouldPanic.Store(false)
	rr = webtest.Serve(s.handleModels, httptest.NewRequest(http.MethodGet, "/v1/models?provider=corp", nil))
	webtest.Status(t, rr, http.StatusOK)
	if !strings.Contains(rr.Body.String(), "recovered-model") {
		t.Fatalf("body after recovery = %s, want recovered-model", rr.Body.String())
	}
}
