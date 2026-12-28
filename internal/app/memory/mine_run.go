package memory

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/term-llm/term-llm/internal/config"
	"github.com/term-llm/term-llm/internal/llm/engine"
	memorydb "github.com/term-llm/term-llm/internal/memory"
	"github.com/term-llm/term-llm/internal/session"
)

func (opts MineOptions) validateMineOptions() (string, error) {
	if err := opts.validateMessageBounds(); err != nil {
		return "", err
	}
	switch {
	case opts.BatchSize <= 0:
		return "", fmt.Errorf("--batch-size must be > 0")
	case opts.Limit < 0:
		return "", fmt.Errorf("--limit must be >= 0")
	case opts.MaxMessages < 0:
		return "", fmt.Errorf("--max-messages must be >= 0")
	case opts.ReadBytes < 0:
		return "", fmt.Errorf("--read-bytes must be >= 0")
	case opts.PromptMaxTokens <= 0:
		return "", fmt.Errorf("--prompt-max-tokens must be > 0")
	case opts.TaxonomyMaxTokens <= 0:
		return "", fmt.Errorf("--taxonomy-max-tokens must be > 0")
	case opts.ToolMaxTurns <= 0:
		return "", fmt.Errorf("--tool-max-turns must be > 0")
	case opts.MaxOutputTokens <= 0:
		return "", fmt.Errorf("--max-output-tokens must be > 0")
	}

	mode := strings.ToLower(strings.TrimSpace(opts.Promote))
	switch mode {
	case "auto":
		if opts.PromoteEvery <= 0 {
			return "", fmt.Errorf("--promote-every must be > 0 when --promote=auto")
		}
	case "always", "never":
	default:
		return "", fmt.Errorf("--promote must be one of: auto, always, never")
	}
	return mode, nil
}

// memoryMineRun accumulates results across a single serial walk and its follow-up phases.
type memoryMineRun struct {
	opts                      *MineOptions
	cfg                       *config.Config
	engine                    *engine.Engine
	memStore                  *memorydb.Store
	sessStore                 session.Store
	fragmentCache             *memoryAgentFragmentCache
	created, updated, skipped int
	batchErrors               []error
	stats                     memoryMineSummaryStats
}

func (r *memoryMineRun) visit(ctx context.Context, position, total int, candidate memoryMineCandidate) (memoryMineCandidateVisitResult, error) {
	opts, store := r.opts, r.memStore
	noAttempt := memoryMineCandidateVisitResult{}
	// Discovery uses a snapshot only to prune completed work. Refresh state at
	// processing time to narrow the stale-state window; monotonic state updates
	// prevent a concurrent miner's newer cursor from being overwritten.
	state, err := store.GetState(ctx, candidate.Session.ID)
	if err != nil {
		return noAttempt, fmt.Errorf("get mining state for session %s: %w", candidate.Session.ID, err)
	}
	startOffset := 0
	if state != nil {
		startOffset = state.LastMinedOffset
	}
	existing, taxonomyMap, err := r.fragmentCache.get(ctx, store, candidate.Agent)
	if err != nil {
		return noAttempt, fmt.Errorf("list existing fragments for agent %s: %w", candidate.Agent, err)
	}
	load, err := opts.loadMessagesForMining(ctx, r.sessStore, candidate, startOffset, taxonomyMap)
	if err != nil {
		var blocked *memoryMessageBlockedError
		if !errors.As(err, &blocked) {
			return noAttempt, fmt.Errorf("load messages for session %s: %w", candidate.Session.ID, err)
		}
		r.batchErrors = append(r.batchErrors, fmt.Errorf("session %s: %w", candidate.Session.ID, err))
		fmt.Fprintf(os.Stderr, "warning: session %s blocked: %v\n", candidate.Session.ID, blocked)
		return noAttempt, nil // No model call, so no extraction attempt used.
	}
	opts.reportMessageScope(candidate.Summary.Number, load)
	bounded := opts.hasMessageBounds()
	if len(load.Messages) == 0 || (bounded && !hasTextEvidence(load.Messages)) {
		switch {
		case bounded && load.SkippedBefore > 0:
			// An empty window must not discard older evidence for a later run.
			fmt.Printf("[%d/%d] #%d nothing in window; checkpoint unchanged\n", position, total, candidate.Summary.Number)
			return noAttempt, nil
		case !opts.DryRun && load.NextOffset > startOffset:
			if err := store.UpsertState(ctx, &memorydb.MiningState{SessionID: candidate.Session.ID, Agent: candidate.Agent, LastMinedOffset: load.NextOffset, MinedAt: time.Now()}); err != nil {
				return noAttempt, err
			}
		}
		fmt.Printf("[%d/%d] #%d no new messages to mine\n", position, total, candidate.Summary.Number)
		return noAttempt, nil
	}
	return r.extract(ctx, position, total, candidate, startOffset, load, len(existing), taxonomyMap)
}

func (r *memoryMineRun) extract(ctx context.Context, position, total int, candidate memoryMineCandidate, startOffset int, load memoryMineLoadResult, existing int, taxonomyMap string) (memoryMineCandidateVisitResult, error) {
	opts, store := r.opts, r.memStore
	visit := memoryMineCandidateVisitResult{Attempted: true}
	prompt := opts.extractionPrompt(candidate, startOffset, load, taxonomyMap)
	stats := opts.newMemoryExtractionStats(candidate, startOffset, load.NextOffset, existing, load, prompt)
	started := time.Now()
	result, err := opts.runExtractionRequest(ctx, r.engine, store, candidate.Agent, prompt.Prompt, &stats)
	if !opts.DryRun {
		// Accepted writes retain their provenance even if a later tool turn fails.
		opts.recordExtractionSources(ctx, store, candidate, startOffset, load, result)
	}
	stats.Duration = time.Since(started)
	if err != nil {
		if opts.ShowStats {
			fmt.Printf("[%d/%d] #%d failed %s\n", position, total, candidate.Summary.Number, stats.oneLine())
			r.stats.add(stats)
		}
		r.fragmentCache.invalidate(candidate.Agent)
		r.batchErrors = append(r.batchErrors, err)
		r.created += result.Created
		r.updated += result.Updated
		fmt.Fprintf(os.Stderr, "warning: session %s batch at offset %d incomplete; cursor retained; create=%d update=%d rejected=%s: %v\n", candidate.Session.ID, startOffset, result.Created, result.Updated, result.rejectionSummary(), err)
		return visit, nil
	}

	if !opts.DryRun {
		if err := store.UpsertState(ctx, &memorydb.MiningState{SessionID: candidate.Session.ID, Agent: candidate.Agent, LastMinedOffset: load.NextOffset, MinedAt: time.Now()}); err != nil {
			return visit, fmt.Errorf("update mining state for session %s: %w", candidate.Session.ID, err)
		}
		if err := r.fragmentCache.applyChanges(ctx, store, candidate.Agent, result.AffectedPaths); err != nil {
			r.fragmentCache.invalidate(candidate.Agent)
			fmt.Fprintf(os.Stderr, "warning: refresh fragment cache for agent %s: %v\n", candidate.Agent, err)
		}
	}

	r.created += result.Created
	r.updated += result.Updated
	r.skipped += result.Skipped
	fmt.Printf("[%d/%d] #%d mined messages [%d,%d): create=%d update=%d skip=%d rejected=%s\n",
		position, total, candidate.Summary.Number, startOffset, load.NextOffset, result.Created, result.Updated, result.Skipped, result.rejectionSummary())
	if opts.ShowStats {
		fmt.Printf("[%d/%d] #%d %s\n", position, total, candidate.Summary.Number, stats.oneLine())
		r.stats.add(stats)
	}
	visit.Successful = true
	return visit, nil
}

func (r *memoryMineRun) finish(ctx context.Context, promoteMode string, successful []memoryMineCandidate, sourceSessions []session.SessionSummary, currentID string) error {
	opts := r.opts
	var phaseErrors []error
	// Optional phases proceed in order even when an earlier phase fails.
	switch {
	case opts.hasMessageBounds():
		fmt.Println("Message-bounded mode: skipping image mining phase; image watermark unchanged.")
	case opts.DryRun:
		fmt.Println("Dry run mode: skipping image mining phase.")
	default:
		count, err := opts.mineGeneratedImages(ctx, r.memStore)
		if err != nil {
			phaseErrors = append(phaseErrors, err)
			fmt.Fprintf(os.Stderr, "warning: image mining incomplete: %v\n", err)
		}
		if count > 0 {
			fmt.Printf("mined %d image fragment(s)\n", count)
		}
	}
	switch {
	case opts.Embed && opts.DryRun:
		fmt.Println("Dry run mode: skipping EMBED phase.")
	case opts.Embed:
		count, err := opts.runMemoryEmbedPhase(ctx, r.cfg, r.memStore)
		if err != nil {
			phaseErrors = append(phaseErrors, err)
			fmt.Fprintf(os.Stderr, "warning: embedding phase: %v\n", err)
		}
		fmt.Printf("embedded %d fragments\n", count)
	}
	phaseErrors = r.promote(ctx, promoteMode, successful, phaseErrors)

	fmt.Printf("Done. create=%d update=%d skip=%d\n", r.created, r.updated, r.skipped)
	if opts.ShowStats {
		r.stats.print()
	}
	if err := r.extractInsights(ctx, sourceSessions, currentID); err != nil {
		phaseErrors = append(phaseErrors, err)
	}
	if len(r.batchErrors) > 0 {
		phaseErrors = append(phaseErrors, fmt.Errorf("%d failed memory batch(es); cursors retained for retry: %w", len(r.batchErrors), errors.Join(r.batchErrors...)))
	}
	return errors.Join(phaseErrors...)
}

func (r *memoryMineRun) promote(ctx context.Context, mode string, successful []memoryMineCandidate, phaseErrors []error) []error {
	opts := r.opts
	if mode == "never" {
		return phaseErrors
	}
	if opts.DryRun {
		fmt.Println("Dry run mode: skipping PROMOTE phase.")
		return phaseErrors
	}
	for _, agent := range minePromoteAgents(opts.Agent, successful) {
		if mode == "auto" {
			due, err := shouldRunAutoPromote(ctx, r.memStore, agent, opts.PromoteEvery)
			switch {
			case err != nil:
				fmt.Fprintf(os.Stderr, "warning: failed checking auto-promote schedule for %s: %v\n", agent, err)
				continue
			case !due:
				continue
			}
		}
		if _, err := runMemoryPromoteFlow(ctx, opts.Env, r.cfg, r.engine, r.memStore, memoryPromoteOptions{
			Agent:          agent,
			RecentMaxBytes: DefaultRecentMaxBytes,
			Model:          strings.TrimSpace(opts.Model),
			QuietNothing:   true,
		}); err != nil {
			phaseErrors = append(phaseErrors, err)
			fmt.Fprintf(os.Stderr, "warning: promote failed for %s: %v\n", agent, err)
		}
	}
	return phaseErrors
}

func (r *memoryMineRun) extractInsights(ctx context.Context, sourceSessions []session.SessionSummary, currentID string) error {
	opts := r.opts
	if !opts.Insights || opts.DryRun {
		return nil
	}
	fmt.Println("\n--- INSIGHT EXTRACTION ---")
	candidates, err := opts.collectInsightCandidates(ctx, r.sessStore, r.memStore, sourceSessions, currentID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: collect insight candidates failed: %v\n", err)
		return nil
	}
	if len(candidates) > 0 {
		fmt.Printf("Insight extraction: %d unprocessed session(s) selected\n", len(candidates))
	}
	count, stats, err := opts.runInsightExtractionPass(ctx, r.cfg, r.engine, r.sessStore, r.memStore, candidates)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: insight extraction failed: %v\n", err)
		return err
	}
	fmt.Printf("insights: %d created/reinforced\n", count)
	if opts.ShowStats {
		stats.print()
	}
	return nil
}
