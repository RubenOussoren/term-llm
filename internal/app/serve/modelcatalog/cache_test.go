package modelcatalog

import (
	"bytes"
	"context"
	"errors"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/term-llm/term-llm/internal/llm"
	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/llm/mockprovider"
	"github.com/term-llm/term-llm/internal/testutil/must"
)

func TestRowCacheZeroValueAndImmutability(t *testing.T) {
	var c RowCache
	now := time.Unix(1_700_000_000, 0)

	input := []core.ModelInfo{{
		ID:                   "m1",
		InputModalities:      []string{"text"},
		ReasoningEfforts:     []string{"low", "high"},
		ReasoningModes:       []string{"auto"},
		AdditionalSpeedTiers: []string{"fast"},
		ServiceTiers:         []core.ModelServiceTier{{ID: "priority", Name: "Fast"}},
	}}
	c.Store("p", input, now)

	// Mutating the input slice and its nested slices must not affect cached rows.
	input[0].ID = "mutated-input"
	input[0].InputModalities[0] = "audio"
	input[0].ReasoningEfforts[0] = "xhigh"
	input[0].ReasoningModes[0] = "off"
	input[0].AdditionalSpeedTiers[0] = "slow"
	input[0].ServiceTiers[0].ID = "other"

	got, fresh := c.Snapshot("p", now.Add(time.Minute))
	if !fresh || len(got) != 1 || got[0].ID != "m1" || got[0].InputModalities[0] != "text" ||
		got[0].ReasoningEfforts[0] != "low" || got[0].ReasoningModes[0] != "auto" ||
		got[0].AdditionalSpeedTiers[0] != "fast" || got[0].ServiceTiers[0].ID != "priority" {
		t.Fatalf("snapshot after input mutation = %+v, fresh=%v", got, fresh)
	}

	// Mutating a returned snapshot must not affect subsequent reads.
	got[0].ID = "mutated-snapshot"
	got[0].ReasoningEfforts[0] = "mutated"
	got[0].ServiceTiers[0].Name = "mutated"

	again, fresh := c.Snapshot("p", now.Add(time.Minute))
	if !fresh || again[0].ID != "m1" || again[0].ReasoningEfforts[0] != "low" || again[0].ServiceTiers[0].Name != "Fast" {
		t.Fatalf("snapshot after caller mutation = %+v, fresh=%v", again, fresh)
	}
}

func TestRowCacheNormalLifetimeIs15MinutesAndEmptyNotCached(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c RowCache
		var calls int

		// Empty successful listing is not cached.
		rows, err := c.Refresh(t.Context(), "p", func(context.Context) ([]core.ModelInfo, bool, error) {
			calls++
			return nil, true, nil
		})
		must.NoErr(t, err)
		if len(rows) != 0 {
			t.Fatalf("empty listing rows = %+v, want empty", rows)
		}
		if snap, fresh := c.Snapshot("p", time.Now()); fresh || len(snap) != 0 {
			t.Fatalf("empty listing was cached: %+v, fresh=%v", snap, fresh)
		}

		// Non-empty current listing stays fresh for 15 minutes.
		list := func(context.Context) ([]core.ModelInfo, bool, error) {
			calls++
			return []core.ModelInfo{{ID: "live"}}, true, nil
		}
		rows, err = c.Refresh(t.Context(), "p", list)
		must.NoErr(t, err)
		if len(rows) != 1 || rows[0].ID != "live" || calls != 2 {
			t.Fatalf("initial refresh = %+v in %d calls", rows, calls)
		}

		time.Sleep(15*time.Minute - time.Second)
		rows, err = c.Refresh(t.Context(), "p", list)
		must.NoErr(t, err)
		if calls != 2 || rows[0].ID != "live" {
			t.Fatalf("before 15m expiry: calls=%d rows=%+v", calls, rows)
		}

		time.Sleep(2 * time.Second)
		rows, err = c.Refresh(t.Context(), "p", list)
		must.NoErr(t, err)
		if calls != 3 || rows[0].ID != "live" {
			t.Fatalf("after 15m expiry: calls=%d rows=%+v", calls, rows)
		}
	})
}

func TestRowCacheFailedRefreshAndOutdatedFreshness(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c RowCache
		answer, current, listErr := "live", true, error(nil)
		calls := 0
		list := func(context.Context) ([]core.ModelInfo, bool, error) {
			calls++
			if listErr != nil {
				return nil, false, listErr
			}
			return []core.ModelInfo{{ID: answer}}, current, nil
		}

		rows, err := c.Refresh(t.Context(), "p", list)
		must.NoErr(t, err)
		if rows[0].ID != "live" {
			t.Fatalf("initial rows = %+v", rows)
		}

		// After 15m expiry, a failed refresh keeps the last good rows and returns the error.
		time.Sleep(16 * time.Minute)
		listErr = errors.New("upstream down")
		rows, err = c.Refresh(t.Context(), "p", list)
		if !errors.Is(err, listErr) || len(rows) != 1 || rows[0].ID != "live" {
			t.Fatalf("failed refresh = %+v, %v; want live + error", rows, err)
		}

		// A not-current listing must not replace the held live rows, and retries after 30s.
		listErr, answer, current = nil, "built-in", false
		rows, err = c.Refresh(t.Context(), "p", list)
		if !errors.Is(err, ErrOutdated) || len(rows) != 1 || rows[0].ID != "live" {
			t.Fatalf("outdated refresh = %+v, %v; want live + ErrOutdated", rows, err)
		}
		callsAfterOutdated := calls

		// Still cached during the 30s retry window.
		time.Sleep(29 * time.Second)
		rows, err = c.Refresh(t.Context(), "p", list)
		must.NoErr(t, err)
		if calls != callsAfterOutdated || rows[0].ID != "live" {
			t.Fatalf("during 30s window: calls=%d (want %d), rows=%+v", calls, callsAfterOutdated, rows)
		}

		// After 30s, retries; a second not-current result still preserves the live rows.
		time.Sleep(2 * time.Second)
		answer, current = "built-in-2", false
		rows, err = c.Refresh(t.Context(), "p", list)
		if !errors.Is(err, ErrOutdated) || rows[0].ID != "live" || calls != callsAfterOutdated+1 {
			t.Fatalf("second outdated refresh = %+v, %v, calls=%d", rows, err, calls)
		}

		// After another 30s, a current listing replaces the held rows.
		time.Sleep(31 * time.Second)
		answer, current = "newer", true
		rows, err = c.Refresh(t.Context(), "p", list)
		must.NoErr(t, err)
		if rows[0].ID != "newer" || calls != callsAfterOutdated+2 {
			t.Fatalf("recovery refresh = %+v, calls=%d", rows, calls)
		}
	})
}

func TestRowCacheColdOutdatedListingRetriesAfter30s(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c RowCache
		answer, current, calls := "built-in", false, 0
		list := func(context.Context) ([]core.ModelInfo, bool, error) {
			calls++
			return []core.ModelInfo{{ID: answer}}, current, nil
		}

		rows, err := c.Refresh(t.Context(), "p", list)
		if !errors.Is(err, ErrOutdated) || len(rows) != 1 || rows[0].ID != "built-in" {
			t.Fatalf("cold outdated refresh = %+v, %v", rows, err)
		}

		time.Sleep(29 * time.Second)
		rows, err = c.Refresh(t.Context(), "p", list)
		must.NoErr(t, err)
		if calls != 1 || rows[0].ID != "built-in" {
			t.Fatalf("before 30s retry: calls=%d rows=%+v", calls, rows)
		}

		time.Sleep(2 * time.Second)
		answer, current = "live", true
		rows, err = c.Refresh(t.Context(), "p", list)
		must.NoErr(t, err)
		if calls != 2 || rows[0].ID != "live" {
			t.Fatalf("after 30s retry: calls=%d rows=%+v", calls, rows)
		}
	})
}

func TestRowCacheRefreshSharedSurvivesFirstCallerCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c RowCache
		var calls atomic.Int32
		release := make(chan struct{})
		list := func(ctx context.Context) ([]core.ModelInfo, bool, error) {
			calls.Add(1)
			select {
			case <-release:
				return []core.ModelInfo{{ID: "shared", ReasoningEfforts: []string{"medium"}}}, true, nil
			case <-ctx.Done():
				return nil, false, ctx.Err()
			}
		}

		firstCtx, cancelFirst := context.WithCancel(t.Context())
		firstErrCh := make(chan error, 1)
		go func() {
			_, err := c.RefreshShared(firstCtx, "p", list)
			firstErrCh <- err
		}()
		synctest.Wait()

		var wg sync.WaitGroup
		results := make([][]core.ModelInfo, 2)
		errs := make([]error, 2)
		for i := range results {
			wg.Go(func() {
				results[i], errs[i] = c.RefreshShared(t.Context(), "p", list)
			})
		}
		synctest.Wait()

		cancelFirst()
		synctest.Wait()
		if err := <-firstErrCh; !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled caller err = %v, want context.Canceled", err)
		}

		close(release)
		wg.Wait()

		if got := calls.Load(); got != 1 {
			t.Fatalf("upstream calls = %d, want 1", got)
		}
		for i, rows := range results {
			must.NoErr(t, errs[i])
			if len(rows) != 1 || rows[0].ID != "shared" {
				t.Fatalf("caller %d rows = %+v", i, rows)
			}
		}
		// Shared callers must not alias each other's slices.
		results[0][0].ReasoningEfforts[0] = "mutated"
		if results[1][0].ReasoningEfforts[0] != "medium" {
			t.Fatalf("caller 1 observed caller 0 mutation: %+v", results[1])
		}
	})
}

func TestRowCacheClosePreventsLateWrites(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c RowCache
		c.Store("existing", []core.ModelInfo{{ID: "before"}}, time.Now())

		release := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			_, err := c.RefreshShared(t.Context(), "inflight", func(context.Context) ([]core.ModelInfo, bool, error) {
				// Intentionally ignore ctx to simulate a lister returning right as shutdown completes.
				<-release
				return []core.ModelInfo{{ID: "late"}}, true, nil
			})
			done <- err
		}()
		synctest.Wait()

		c.Close()
		close(release)
		synctest.Wait()

		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("in-flight refresh after Close err = %v, want context.Canceled", err)
		}
		c.Store("after", []core.ModelInfo{{ID: "never"}}, time.Now())
		for _, key := range []string{"existing", "inflight", "after"} {
			if rows, fresh := c.Snapshot(key, time.Now()); fresh || len(rows) != 0 {
				t.Fatalf("key %q repopulated after Close: %+v, fresh=%v", key, rows, fresh)
			}
		}
		var called atomic.Bool
		if rows, err := c.Refresh(t.Context(), "new", func(context.Context) ([]core.ModelInfo, bool, error) {
			called.Store(true)
			return []core.ModelInfo{{ID: "should-not-run"}}, true, nil
		}); !errors.Is(err, context.Canceled) || len(rows) != 0 || called.Load() {
			t.Fatalf("Refresh after Close = %+v, %v, called=%v", rows, err, called.Load())
		}
	})
}

type cleanupTrackingProvider struct {
	*mockprovider.MockProvider
	cleaned atomic.Int32
}

func (p *cleanupTrackingProvider) CleanupMCP() {
	p.cleaned.Add(1)
}

func TestProviderFlightDeduplicatesIsolatesCancelsAndCleansUpOnShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		providers := map[string]core.Provider{}
		closed := false
		shutdownCh := make(chan struct{})
		var flight ProviderFlight

		lookup := func(name string) func() (core.Provider, error) {
			return func() (core.Provider, error) {
				mu.Lock()
				defer mu.Unlock()
				if closed {
					return nil, context.Canceled
				}
				return providers[name], nil
			}
		}
		store := func(name string) func(core.Provider) (core.Provider, bool, error) {
			return func(p core.Provider) (core.Provider, bool, error) {
				mu.Lock()
				defer mu.Unlock()
				if closed {
					return nil, false, context.Canceled
				}
				if kept := providers[name]; kept != nil {
					return kept, false, nil
				}
				providers[name] = p
				return p, true, nil
			}
		}

		var alphaBuilds atomic.Int32
		releaseAlpha := make(chan struct{})
		alphaBuilt := &cleanupTrackingProvider{MockProvider: mockprovider.NewMockProvider("alpha")}

		var wg sync.WaitGroup
		alphaGot := make([]core.Provider, 2)
		alphaErrs := make([]error, 2)
		for i := range alphaGot {
			wg.Go(func() {
				alphaGot[i], alphaErrs[i] = flight.Get(t.Context(), "alpha", shutdownCh, lookup("alpha"), func() (core.Provider, error) {
					alphaBuilds.Add(1)
					<-releaseAlpha
					return alphaBuilt, nil
				}, store("alpha"))
			})
		}
		synctest.Wait()

		// A third caller for alpha whose context cancels must return promptly.
		cancelCtx, cancel := context.WithCancel(t.Context())
		cancelErrCh := make(chan error, 1)
		go func() {
			_, err := flight.Get(cancelCtx, "alpha", shutdownCh, lookup("alpha"), func() (core.Provider, error) {
				t.Error("cancelled caller should have joined in-flight build")
				return nil, nil
			}, store("alpha"))
			cancelErrCh <- err
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		if err := <-cancelErrCh; !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled caller err = %v, want context.Canceled", err)
		}

		// A different provider must build immediately without waiting for alpha.
		betaBuilt := &cleanupTrackingProvider{MockProvider: mockprovider.NewMockProvider("beta")}
		gotBeta, err := flight.Get(t.Context(), "beta", shutdownCh, lookup("beta"), func() (core.Provider, error) {
			return betaBuilt, nil
		}, store("beta"))
		must.NoErr(t, err)
		if gotBeta != betaBuilt {
			t.Fatalf("beta provider = %v, want %v", gotBeta, betaBuilt)
		}

		close(releaseAlpha)
		wg.Wait()
		if alphaBuilds.Load() != 1 {
			t.Fatalf("alpha builds = %d, want 1", alphaBuilds.Load())
		}
		for i := range alphaGot {
			must.NoErr(t, alphaErrs[i])
			if alphaGot[i] != alphaBuilt {
				t.Fatalf("alpha[%d] = %v, want %v", i, alphaGot[i], alphaBuilt)
			}
		}

		// Shutdown during gamma construction must cancel the caller promptly,
		// clean up gamma when build completes, and not retain it.
		releaseGamma := make(chan struct{})
		gammaBuilt := &cleanupTrackingProvider{MockProvider: mockprovider.NewMockProvider("gamma")}
		gammaErrCh := make(chan error, 1)
		go func() {
			_, err := flight.Get(t.Context(), "gamma", shutdownCh, lookup("gamma"), func() (core.Provider, error) {
				<-releaseGamma
				return gammaBuilt, nil
			}, store("gamma"))
			gammaErrCh <- err
		}()
		synctest.Wait()

		mu.Lock()
		closed = true
		mu.Unlock()
		close(shutdownCh)
		synctest.Wait()

		if err := <-gammaErrCh; !errors.Is(err, context.Canceled) {
			t.Fatalf("gamma err on shutdown = %v, want context.Canceled", err)
		}
		close(releaseGamma)
		synctest.Wait()

		if got := gammaBuilt.cleaned.Load(); got != 1 {
			t.Fatalf("gamma CleanupMCP calls = %d, want 1", got)
		}
		mu.Lock()
		_, retained := providers["gamma"]
		mu.Unlock()
		if retained {
			t.Fatal("gamma was retained in providers map after shutdown")
		}
	})
}

func captureStdLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	origOut, origFlags := log.Writer(), log.Flags()
	log.SetOutput(&buf)
	t.Cleanup(func() {
		log.SetOutput(origOut)
		log.SetFlags(origFlags)
	})
	return &buf
}

func TestRowCacheRefreshSharedRecoversPanic(t *testing.T) {
	logBuf := captureStdLog(t)
	synctest.Test(t, func(t *testing.T) {
		var c RowCache
		rows, err := c.RefreshShared(t.Context(), "p", func(context.Context) ([]core.ModelInfo, bool, error) {
			return []core.ModelInfo{{ID: "good"}}, true, nil
		})
		must.NoErr(t, err)
		if len(rows) != 1 || rows[0].ID != "good" {
			t.Fatalf("initial rows = %+v", rows)
		}

		// Expire the cache, then panic inside a shared listing with two waiters.
		time.Sleep(16 * time.Minute)
		release := make(chan struct{})
		var calls atomic.Int32
		panicList := func(context.Context) ([]core.ModelInfo, bool, error) {
			calls.Add(1)
			<-release
			panic("listing-secret-panic")
		}

		var wg sync.WaitGroup
		gotRows := make([][]core.ModelInfo, 2)
		gotErrs := make([]error, 2)
		for i := range gotRows {
			wg.Go(func() {
				gotRows[i], gotErrs[i] = c.RefreshShared(t.Context(), "p", panicList)
			})
		}
		synctest.Wait()
		close(release)
		wg.Wait()

		if calls.Load() != 1 {
			t.Fatalf("calls = %d, want 1", calls.Load())
		}
		for i := range gotRows {
			if gotErrs[i] == nil {
				t.Fatalf("waiter %d err = nil, want error", i)
			}
			msg := gotErrs[i].Error()
			if strings.Contains(msg, "goroutine ") || strings.Contains(msg, "listing-secret-panic") {
				t.Fatalf("waiter %d error leaked stack or panic detail: %q", i, msg)
			}
			if len(gotRows[i]) != 1 || gotRows[i][0].ID != "good" {
				t.Fatalf("waiter %d rows = %+v, want last good rows", i, gotRows[i])
			}
		}
		logged := logBuf.String()
		if !strings.Contains(logged, "listing-secret-panic") || !strings.Contains(logged, "goroutine ") {
			t.Fatalf("panic log missing value or stack: %q", logged)
		}
		if count := strings.Count(logged, "panicked:"); count != 1 {
			t.Fatalf("logged panic %d times, want 1: %q", count, logged)
		}

		// Panic must not be cached; a subsequent request retries and succeeds.
		recovered, err := c.RefreshShared(t.Context(), "p", func(context.Context) ([]core.ModelInfo, bool, error) {
			return []core.ModelInfo{{ID: "recovered"}}, true, nil
		})
		must.NoErr(t, err)
		if len(recovered) != 1 || recovered[0].ID != "recovered" {
			t.Fatalf("retry after panic = %+v, want [recovered]", recovered)
		}

		// Close's idle channel must not close until the panic has been logged.
		time.Sleep(16 * time.Minute)
		logBuf.Reset()
		release2 := make(chan struct{})
		go func() {
			_, _ = c.RefreshShared(t.Context(), "p", func(context.Context) ([]core.ModelInfo, bool, error) {
				<-release2
				panic("logged-before-idle")
			})
		}()
		synctest.Wait()
		done := c.Close()
		close(release2)
		<-done
		if got := logBuf.String(); !strings.Contains(got, "logged-before-idle") {
			t.Fatalf("Close channel closed before panic was logged: %q", got)
		}
	})
}

func TestProviderFlightGetRecoversPanic(t *testing.T) {
	logBuf := captureStdLog(t)
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		providers := map[string]core.Provider{}
		var flight ProviderFlight
		lookup := func() (core.Provider, error) {
			mu.Lock()
			defer mu.Unlock()
			return providers["p"], nil
		}
		store := func(p core.Provider) (core.Provider, bool, error) {
			mu.Lock()
			defer mu.Unlock()
			providers["p"] = p
			return p, true, nil
		}

		release := make(chan struct{})
		var builds atomic.Int32
		panicBuild := func() (core.Provider, error) {
			builds.Add(1)
			<-release
			panic("builder-secret-panic")
		}

		var wg sync.WaitGroup
		gotProviders := make([]core.Provider, 2)
		gotErrs := make([]error, 2)
		for i := range gotProviders {
			wg.Go(func() {
				gotProviders[i], gotErrs[i] = flight.Get(t.Context(), "p", nil, lookup, panicBuild, store)
			})
		}
		synctest.Wait()
		close(release)
		wg.Wait()

		if builds.Load() != 1 {
			t.Fatalf("builds = %d, want 1", builds.Load())
		}
		for i := range gotProviders {
			if gotProviders[i] != nil {
				t.Fatalf("waiter %d got provider %v on panic", i, gotProviders[i])
			}
			if gotErrs[i] == nil {
				t.Fatalf("waiter %d err = nil, want error", i)
			}
			msg := gotErrs[i].Error()
			if strings.Contains(msg, "goroutine ") || strings.Contains(msg, "builder-secret-panic") {
				t.Fatalf("waiter %d error leaked stack or panic detail: %q", i, msg)
			}
		}
		logged := logBuf.String()
		if !strings.Contains(logged, "builder-secret-panic") || !strings.Contains(logged, "goroutine ") {
			t.Fatalf("panic log missing value or stack: %q", logged)
		}
		if count := strings.Count(logged, "panicked:"); count != 1 {
			t.Fatalf("logged panic %d times, want 1: %q", count, logged)
		}
		if len(providers) != 0 {
			t.Fatalf("panicking build retained provider: %+v", providers)
		}

		// A later request retries cleanly.
		okProvider := mockprovider.NewMockProvider("p")
		got, err := flight.Get(t.Context(), "p", nil, lookup, func() (core.Provider, error) {
			return okProvider, nil
		}, store)
		must.NoErr(t, err)
		if got != okProvider {
			t.Fatalf("retry after panic = %v, want %v", got, okProvider)
		}

		// Close's idle channel must not close until a construction panic has been logged.
		logBuf.Reset()
		release2 := make(chan struct{})
		go func() {
			_, _ = flight.Get(t.Context(), "other", nil, func() (core.Provider, error) { return nil, nil }, func() (core.Provider, error) {
				<-release2
				panic("build-logged-before-idle")
			}, store)
		}()
		synctest.Wait()
		done := flight.Close()
		close(release2)
		<-done
		if got := logBuf.String(); !strings.Contains(got, "build-logged-before-idle") {
			t.Fatalf("Close channel closed before panic was logged: %q", got)
		}
	})
}

func TestRowCacheCloseWaitsForDetachedListingAndRejectsNewWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c RowCache
		release := make(chan struct{})
		callerCtx, cancel := context.WithCancel(t.Context())
		callerDone := make(chan error, 1)
		go func() {
			_, err := c.RefreshShared(callerCtx, "p", func(context.Context) ([]core.ModelInfo, bool, error) {
				<-release
				return []core.ModelInfo{{ID: "late"}}, true, nil
			})
			callerDone <- err
		}()
		synctest.Wait()

		// Caller exits early, leaving the detached listing in flight.
		cancel()
		synctest.Wait()
		if err := <-callerDone; !errors.Is(err, context.Canceled) {
			t.Fatalf("caller err = %v, want context.Canceled", err)
		}

		done := c.Close()
		select {
		case <-done:
			t.Fatal("Close channel closed while listing was still active")
		default:
		}

		// New refreshes after Close must not run list.
		var ran atomic.Bool
		if _, err := c.RefreshShared(t.Context(), "other", func(context.Context) ([]core.ModelInfo, bool, error) {
			ran.Store(true)
			return []core.ModelInfo{{ID: "nope"}}, true, nil
		}); !errors.Is(err, context.Canceled) || ran.Load() {
			t.Fatalf("RefreshShared after Close = %v, ran=%v", err, ran.Load())
		}

		close(release)
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("Close channel did not close after active listing finished")
		}
	})
}

func TestProviderFlightCloseWaitsAndRejectsNewWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var flight ProviderFlight
		release := make(chan struct{})
		lookup := func() (core.Provider, error) { return nil, nil }
		store := func(p core.Provider) (core.Provider, bool, error) { return nil, false, context.Canceled }

		callerCtx, cancel := context.WithCancel(t.Context())
		callerDone := make(chan error, 1)
		built := &cleanupTrackingProvider{MockProvider: mockprovider.NewMockProvider("p")}
		go func() {
			_, err := flight.Get(callerCtx, "p", nil, lookup, func() (core.Provider, error) {
				<-release
				return built, nil
			}, store)
			callerDone <- err
		}()
		synctest.Wait()

		cancel()
		synctest.Wait()
		if err := <-callerDone; !errors.Is(err, context.Canceled) {
			t.Fatalf("caller err = %v, want context.Canceled", err)
		}

		done := flight.Close()
		select {
		case <-done:
			t.Fatal("Close channel closed while build was still active")
		default:
		}

		// New Get after Close must not run build.
		var builtAfterClose atomic.Bool
		if _, err := flight.Get(t.Context(), "other", nil, lookup, func() (core.Provider, error) {
			builtAfterClose.Store(true)
			return mockprovider.NewMockProvider("other"), nil
		}, store); !errors.Is(err, context.Canceled) || builtAfterClose.Load() {
			t.Fatalf("Get after Close = %v, ran=%v", err, builtAfterClose.Load())
		}

		close(release)
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("Close channel did not close after active build finished")
		}
		if got := built.cleaned.Load(); got != 1 {
			t.Fatalf("CleanupMCP calls = %d, want 1", got)
		}
	})
}

func TestRowCacheEmptyCurrentListingDeletesExpiredEntry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c RowCache
		rows, err := c.Refresh(t.Context(), "p", func(context.Context) ([]core.ModelInfo, bool, error) {
			return []core.ModelInfo{{ID: "removed-model"}}, true, nil
		})
		must.NoErr(t, err)
		if len(rows) != 1 || rows[0].ID != "removed-model" {
			t.Fatalf("initial rows = %+v", rows)
		}

		// After expiry, an empty current listing must clear the expired entry
		// and remain uncached so removed models are not resurrected later.
		time.Sleep(16 * time.Minute)
		rows, err = c.Refresh(t.Context(), "p", func(context.Context) ([]core.ModelInfo, bool, error) {
			return nil, true, nil
		})
		must.NoErr(t, err)
		if len(rows) != 0 {
			t.Fatalf("empty current listing = %+v, want empty", rows)
		}
		if snap, fresh := c.Snapshot("p", time.Now()); fresh || len(snap) != 0 {
			t.Fatalf("snapshot after empty current listing = %+v, fresh=%v", snap, fresh)
		}

		// A later failed refresh must not resurrect the deleted entry.
		failErr := errors.New("upstream 503")
		rows, err = c.Refresh(t.Context(), "p", func(context.Context) ([]core.ModelInfo, bool, error) {
			return nil, false, failErr
		})
		if !errors.Is(err, failErr) || len(rows) != 0 {
			t.Fatalf("failed refresh after empty current = %+v, %v; want empty + error", rows, err)
		}

		// A later empty not-current refresh must also not resurrect the deleted entry.
		rows, err = c.Refresh(t.Context(), "p", func(context.Context) ([]core.ModelInfo, bool, error) {
			return nil, false, nil
		})
		if !errors.Is(err, ErrOutdated) || len(rows) != 0 {
			t.Fatalf("empty not-current after empty current = %+v, %v; want empty + ErrOutdated", rows, err)
		}
	})
}

func TestRowCacheEmptyNotCurrentListingKeepsPreviousRows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c RowCache
		rows, err := c.Refresh(t.Context(), "p", func(context.Context) ([]core.ModelInfo, bool, error) {
			return []core.ModelInfo{{ID: "good"}}, true, nil
		})
		must.NoErr(t, err)
		if len(rows) != 1 || rows[0].ID != "good" {
			t.Fatalf("initial rows = %+v", rows)
		}

		time.Sleep(16 * time.Minute)
		rows, err = c.Refresh(t.Context(), "p", func(context.Context) ([]core.ModelInfo, bool, error) {
			return nil, false, nil
		})
		if !errors.Is(err, ErrOutdated) || len(rows) != 1 || rows[0].ID != "good" {
			t.Fatalf("empty not-current refresh = %+v, %v; want [good] + ErrOutdated", rows, err)
		}
	})
}

type stubFreshnessProvider struct {
	*mockprovider.MockProvider
	rows  []core.ModelInfo
	fresh bool
}

func (p *stubFreshnessProvider) ListModels(context.Context) ([]core.ModelInfo, error) {
	return p.rows, nil
}

func (p *stubFreshnessProvider) ListModelsWithFreshness(context.Context) ([]core.ModelInfo, bool, error) {
	return p.rows, p.fresh, nil
}

type stubPlainListerProvider struct {
	*mockprovider.MockProvider
	rows []core.ModelInfo
}

func (p *stubPlainListerProvider) ListModels(context.Context) ([]core.ModelInfo, error) {
	return p.rows, nil
}

func TestListPassesFreshnessThroughRetryProvider(t *testing.T) {
	inner := &stubFreshnessProvider{
		MockProvider: mockprovider.NewMockProvider("chatgpt"),
		rows:         []core.ModelInfo{{ID: "built-in"}},
		fresh:        false,
	}
	wrapped := llm.WrapWithRetry(inner, llm.RetryConfig{})

	rows, current, err := List(t.Context(), wrapped)
	must.NoErr(t, err)
	if current || len(rows) != 1 || rows[0].ID != "built-in" {
		t.Fatalf("List(wrapped not-current) = (%+v, current=%v), want ([built-in], false)", rows, current)
	}

	inner.rows = []core.ModelInfo{{ID: "live"}}
	inner.fresh = true
	rows, current, err = List(t.Context(), wrapped)
	must.NoErr(t, err)
	if !current || len(rows) != 1 || rows[0].ID != "live" {
		t.Fatalf("List(wrapped current) = (%+v, current=%v), want ([live], true)", rows, current)
	}

	plainWrapped := llm.WrapWithRetry(&stubPlainListerProvider{
		MockProvider: mockprovider.NewMockProvider("plain"),
		rows:         []core.ModelInfo{{ID: "m1"}},
	}, llm.RetryConfig{})
	rows, current, err = List(t.Context(), plainWrapped)
	must.NoErr(t, err)
	if !current || len(rows) != 1 || rows[0].ID != "m1" {
		t.Fatalf("List(plain wrapped) = (%+v, current=%v), want ([m1], true)", rows, current)
	}

	unsupportedWrapped := llm.WrapWithRetry(mockprovider.NewMockProvider("debug"), llm.RetryConfig{})
	if _, _, err := List(t.Context(), unsupportedWrapped); !errors.Is(err, llm.ErrListModelsUnsupported) {
		t.Fatalf("List(unsupported wrapped) err = %v, want ErrListModelsUnsupported", err)
	}
}
