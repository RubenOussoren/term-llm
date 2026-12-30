package modelcatalog

import (
	"context"
	"errors"
	"fmt"
	"log"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/term-llm/term-llm/internal/llm"
	"github.com/term-llm/term-llm/internal/llm/core"
)

const (
	freshTTL    = 15 * time.Minute
	outdatedTTL = 30 * time.Second
)

// ErrOutdated accompanies usable rows that the provider could not refresh from
// live upstream data.
var ErrOutdated = errors.New("couldn't refresh the model list, using the last one")

// ListFunc lists models and reports whether the rows are current.
type ListFunc func(context.Context) (rows []core.ModelInfo, current bool, err error)

// List asks provider for its models, preferring ListModelsWithFreshness so the
// cache can distinguish live listings from stale or built-in fallbacks.
func List(ctx context.Context, provider core.Provider) ([]core.ModelInfo, bool, error) {
	var rows []core.ModelInfo
	current, err := true, llm.ErrListModelsUnsupported
	switch lister := provider.(type) {
	case interface {
		ListModelsWithFreshness(context.Context) ([]core.ModelInfo, bool, error)
	}:
		rows, current, err = lister.ListModelsWithFreshness(ctx)
	case interface {
		ListModels(context.Context) ([]core.ModelInfo, error)
	}:
		rows, err = lister.ListModels(ctx)
	}
	if err == nil {
		err = ctx.Err()
	}
	return rows, current, err
}

// flightGate tracks active operations and shutdown closure. Callers hold their
// own mutex for all methods so closed state stays atomic with sibling fields.
type flightGate struct {
	closed bool
	active int
	idle   chan struct{}
}

func (g *flightGate) begin() bool {
	if g.closed {
		return false
	}
	if g.active == 0 {
		g.idle = make(chan struct{})
	}
	g.active++
	return true
}

func (g *flightGate) end() {
	g.active--
	if g.active == 0 {
		close(g.idle)
		g.idle = nil
	}
}

func (g *flightGate) close() <-chan struct{} {
	g.closed = true
	if g.idle != nil {
		return g.idle
	}
	done := make(chan struct{})
	close(done)
	return done
}

type rowEntry struct {
	rows      []core.ModelInfo
	expiresAt time.Time
	current   bool
}

// RowCache holds the last listing for each key. Its zero value is ready to use.
// Once Close is called, existing entries are discarded, later writes and new
// refreshes are rejected, and Close's channel closes once active refreshes end.
type RowCache struct {
	mu      sync.Mutex
	gate    flightGate // shares mu with entries so Close atomically blocks stores and refreshes
	entries map[string]rowEntry
	shared  singleflight.Group
}

// Store records rows for key with the standard 15-minute freshness window.
// Empty slices and writes after Close are ignored.
func (c *RowCache) Store(key string, rows []core.ModelInfo, now time.Time) {
	if len(rows) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gate.closed {
		return
	}
	c.storeLocked(key, rows, true, now, freshTTL)
}

func (c *RowCache) storeLocked(key string, rows []core.ModelInfo, current bool, now time.Time, ttl time.Duration) {
	if c.entries == nil {
		c.entries = make(map[string]rowEntry)
	}
	c.entries[key] = rowEntry{
		rows:      cloneRows(rows),
		expiresAt: now.Add(ttl),
		current:   current,
	}
}

// Snapshot returns a defensive copy of the cached rows and reports whether they
// are fresh. Expired rows stay available so callers can keep them when a
// refresh fails.
func (c *RowCache) Snapshot(key string, now time.Time) ([]core.ModelInfo, bool) {
	rows, fresh, _ := c.snapshot(key, now)
	return rows, fresh
}

func (c *RowCache) snapshot(key string, now time.Time) ([]core.ModelInfo, bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gate.closed {
		return nil, false, true
	}
	entry := c.entries[key]
	if len(entry.rows) == 0 {
		return nil, false, false
	}
	return cloneRows(entry.rows), now.Before(entry.expiresAt), false
}

// Close discards all cached rows, rejects future writes and refreshes, and
// returns a channel that closes once all active refreshes finish.
func (c *RowCache) Close() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = nil
	return c.gate.close()
}

func (c *RowCache) beginRefresh(key string, now time.Time) (rows []core.ModelInfo, fresh, admitted bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gate.closed {
		return nil, false, false
	}
	entry := c.entries[key]
	if len(entry.rows) > 0 && now.Before(entry.expiresAt) {
		return cloneRows(entry.rows), true, false
	}
	return nil, false, c.gate.begin()
}

func (c *RowCache) endRefresh() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gate.end()
}

// Refresh returns fresh rows, calling list when missing or expired. A failed
// refresh keeps and returns the last held rows alongside the error. Not-current
// rows never replace better rows already held and are retried after 30 seconds.
func (c *RowCache) Refresh(ctx context.Context, key string, list ListFunc) ([]core.ModelInfo, error) {
	return c.refresh(ctx, key, list, false)
}

func (c *RowCache) refresh(ctx context.Context, key string, list ListFunc, recoverPanic bool) (rows []core.ModelInfo, err error) {
	rows, fresh, admitted := c.beginRefresh(key, time.Now())
	if !admitted {
		if fresh {
			return rows, nil
		}
		return nil, context.Canceled
	}
	defer c.endRefresh()
	if recoverPanic {
		// Registered after endRefresh so any panic is logged before Close's channel closes.
		defer func() {
			if r := recover(); r != nil {
				rows = c.staleRows(key)
				err = recoverFlightPanic("list models", key, r)
			}
		}()
	}
	listed, current, err := list(ctx)
	if err != nil {
		return c.staleRows(key), err
	}
	return c.commit(key, listed, current, time.Now())
}

// RefreshShared is Refresh with one in-flight listing per key. The shared
// listing outlives an individual caller that cancels; callers must bound list
// with any request timeout and server shutdown signal. Panics inside list are
// recovered into an ordinary error so singleflight cannot crash the process.
func (c *RowCache) RefreshShared(ctx context.Context, key string, list ListFunc) ([]core.ModelInfo, error) {
	rows, fresh, closed := c.snapshot(key, time.Now())
	if closed {
		return nil, context.Canceled
	}
	if fresh {
		return rows, nil
	}
	if err := ctx.Err(); err != nil {
		return rows, err
	}
	listing := c.shared.DoChan(key, func() (any, error) {
		return c.refresh(context.WithoutCancel(ctx), key, list, true)
	})
	select {
	case <-ctx.Done():
		return c.staleRows(key), ctx.Err()
	case result := <-listing:
		listed, _ := result.Val.([]core.ModelInfo)
		return cloneRows(listed), result.Err
	}
}

func (c *RowCache) staleRows(key string) []core.ModelInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gate.closed {
		return nil
	}
	return cloneRows(c.entries[key].rows)
}

func (c *RowCache) commit(key string, listed []core.ModelInfo, current bool, now time.Time) ([]core.ModelInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gate.closed {
		return nil, context.Canceled
	}
	prev := c.entries[key]
	if !current {
		if len(prev.rows) > 0 && (prev.current || len(listed) == 0) {
			listed = prev.rows
			current = prev.current
		}
		if len(listed) > 0 {
			c.storeLocked(key, listed, current, now, outdatedTTL)
		}
		return cloneRows(listed), ErrOutdated
	}
	if len(listed) == 0 {
		delete(c.entries, key)
		return nil, nil
	}
	c.storeLocked(key, listed, true, now, freshTTL)
	return cloneRows(listed), nil
}

func cloneRows(rows []core.ModelInfo) []core.ModelInfo {
	if len(rows) == 0 {
		return nil
	}
	out := slices.Clone(rows)
	for i := range out {
		out[i].InputModalities = slices.Clone(out[i].InputModalities)
		out[i].ServiceTiers = slices.Clone(out[i].ServiceTiers)
		out[i].AdditionalSpeedTiers = slices.Clone(out[i].AdditionalSpeedTiers)
		out[i].ReasoningEfforts = slices.Clone(out[i].ReasoningEfforts)
		out[i].ReasoningModes = slices.Clone(out[i].ReasoningModes)
	}
	return out
}

func recoverFlightPanic(op, key string, r any) error {
	log.Printf("[serve] modelcatalog %s(%q) panicked: %v\n%s", op, key, r, debug.Stack())
	return fmt.Errorf("%s failed unexpectedly", op)
}
