package voicehandover

import (
	"context"
	"crypto/rand"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/term-llm/term-llm/internal/llm/core"
)

// FrameTracker belongs to one call. Its zero value is unarmed.
type FrameTracker struct {
	mu              sync.Mutex
	disabled        bool
	provider, model string
	pending         *frameRequest
}

type frameRequest struct {
	session, delegation, token string
	ctx                        context.Context
	cancel                     context.CancelFunc
	uploading                  bool
	ready                      chan struct{}
	frames                     []string // nil until answered; an empty slice is a decline
}

// Enable pins the first supported target for the lifetime of the call.
func (t *FrameTracker) Enable(provider, model string) string {
	switch provider {
	case "claude-bin", "agy-bin", "chatgpt":
	default:
		return ""
	}
	if strings.TrimSpace(model) == "" {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.disabled || (t.provider != "" && (provider != t.provider || model != t.model)) {
		return ""
	}
	t.provider, t.model = provider, model
	return provider + ":" + model
}

// Disable permanently revokes camera access, including any outstanding request.
func (t *FrameTracker) Disable() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.disabled = true
	if p := t.pending; p != nil {
		p.cancel()
		t.pending = nil
	}
}

// Attach requests frames only for an explicit voice view request. The marker
// is checked on input, not on the assembled prompt or conversation history.
func (t *FrameTracker) Attach(ctx context.Context, sessionID, delegationID, provider, model, input string, msg core.Message, emit func(map[string]any) bool) core.Message {
	if !strings.HasPrefix(strings.TrimSpace(input), "[view]") {
		return msg
	}
	if question := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(msg.DisplayText), "[view]")); question != "" {
		msg.DisplayText = question
	}
	var frames []string
	if emit != nil && strings.TrimSpace(sessionID) != "" && strings.TrimSpace(delegationID) != "" {
		if p := t.begin(ctx, sessionID, delegationID, provider, model); p != nil {
			frames = t.wait(p, provider+":"+model, emit)
		}
	}
	instruction := core.LiveViewUnavailable
	if len(frames) > 0 {
		instruction = core.LiveViewInstruction
	}
	msg.Parts = append(slices.Clip(msg.Parts), core.Part{Type: core.PartText, Text: instruction, Ephemeral: true})
	for _, frame := range frames {
		msg.Parts = append(msg.Parts, core.Part{
			Type:      core.PartImage,
			Ephemeral: true,
			ImageData: &core.ToolImageData{MediaType: "image/jpeg", Base64: frame},
		})
	}
	return msg
}

func (t *FrameTracker) begin(ctx context.Context, session, delegation, provider, model string) *frameRequest {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.disabled || t.pending != nil || t.provider == "" || provider != t.provider || model != t.model || ctx.Err() != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	t.pending = &frameRequest{session: session, delegation: delegation, token: rand.Text(), ctx: ctx, cancel: cancel, ready: make(chan struct{})}
	return t.pending
}

func (t *FrameTracker) wait(p *frameRequest, target string, emit func(map[string]any) bool) []string {
	defer p.cancel()
	// Host emission can take the call lock or synchronously trigger an upload.
	sent := emit(map[string]any{
		"session_id":    p.session,
		"delegation_id": p.delegation,
		"request_id":    p.token,
		"frame_target":  target,
	})
	if sent {
		select {
		case <-p.ready:
		case <-p.ctx.Done():
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.pending != p {
		return nil
	}
	t.pending = nil
	if !sent || p.ctx.Err() != nil {
		return nil
	}
	return p.frames
}
