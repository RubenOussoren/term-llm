package modelcatalog

import (
	"context"
	"sync"

	"golang.org/x/sync/singleflight"

	"github.com/term-llm/term-llm/internal/llm/core"
)

// ProviderFlight deduplicates concurrent provider construction per name while
// allowing different provider names to construct in parallel and callers to
// cancel promptly. Its zero value is ready to use.
type ProviderFlight struct {
	mu    sync.Mutex
	gate  flightGate
	group singleflight.Group
}

func (f *ProviderFlight) isClosed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.gate.closed
}

func (f *ProviderFlight) begin() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.gate.begin()
}

func (f *ProviderFlight) end() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gate.end()
}

// Close rejects new provider constructions and returns a channel that closes
// once all in-flight constructions finish.
func (f *ProviderFlight) Close() <-chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.gate.close()
}

// Get returns a cached provider from lookup or builds one via build, sharing
// any in-flight construction for name. lookup and store synchronize with the
// caller's provider map and shutdown state; build runs outside those locks.
// If store does not retain the newly built provider (e.g. because shutdown
// happened during construction or another caller won), CleanupProvider runs on it.
// Panics inside the flight callback are recovered into a short ordinary error.
func (f *ProviderFlight) Get(
	ctx context.Context,
	name string,
	shutdown <-chan struct{},
	lookup func() (core.Provider, error),
	build func() (core.Provider, error),
	store func(core.Provider) (kept core.Provider, stored bool, err error),
) (core.Provider, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case <-shutdown:
		return nil, context.Canceled
	default:
	}
	if f.isClosed() {
		return nil, context.Canceled
	}
	if p, err := lookup(); p != nil || err != nil {
		return p, err
	}
	ch := f.group.DoChan(name, func() (val any, err error) {
		if !f.begin() {
			return nil, context.Canceled
		}
		defer f.end()
		// Registered after end so any panic is logged before Close's channel closes.
		defer func() {
			if r := recover(); r != nil {
				val = nil
				err = recoverFlightPanic("build model provider", name, r)
			}
		}()
		if p, err := lookup(); p != nil || err != nil {
			return p, err
		}
		p, err := build()
		if err != nil {
			return nil, err
		}
		kept, stored, err := store(p)
		if !stored {
			CleanupProvider(p)
		}
		if err != nil {
			return nil, err
		}
		return kept, nil
	})
	select {
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		p, _ := res.Val.(core.Provider)
		return p, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-shutdown:
		return nil, context.Canceled
	}
}

// CleanupProvider releases MCP or subprocess resources held by p when supported.
func CleanupProvider(p core.Provider) {
	if cleaner, ok := p.(interface{ CleanupMCP() }); ok {
		cleaner.CleanupMCP()
	}
}
