package serve

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"net/http"
	"testing"

	"github.com/term-llm/term-llm/internal/config"
	"github.com/term-llm/term-llm/internal/live"
	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/session"
	"github.com/term-llm/term-llm/internal/testutil/must"
	"github.com/term-llm/term-llm/internal/testutil/webtest"
)

func TestLiveFrameDelegation(t *testing.T) {
	for _, target := range []struct{ provider, model string }{{"claude-bin", "opus"}, {"agy-bin", "gemini-4-neon"}, {"chatgpt", "gpt-5.4"}} {
		t.Run(target.provider, func(t *testing.T) {
			srv, provider, store := newVoiceHandoverTestServer(t, target.provider, target.model, false)
			srv.cfgRef.Live.Video.Frames = true
			ctx := context.Background()
			must.NoErr(t, store.Create(ctx, &session.Session{ID: "visual", Provider: target.provider, ProviderKey: target.provider, Model: target.model, Mode: session.ModeChat, Origin: session.OriginWeb}))
			provider.AddTextResponse("A small square.").AddTextResponse("Next turn.")
			voice := &stubLiveSession{events: make(chan live.Event, 16), closed: make(chan struct{})}
			srv.liveProviderFactory = func(config.LiveConfig) (live.Provider, error) { return &stubLiveProvider{session: voice}, nil }
			t.Cleanup(func() { srv.closeLiveSessions(ctx) })
			start := webtest.Serve(srv.handleLiveSessions, webtest.JSON("POST", "/v1/live/sessions", `{"sdp":"v=0","session_id":"visual","frame_handover":true}`))
			webtest.Status(t, start, http.StatusOK)
			var started map[string]any
			must.NoErr(t, json.Unmarshal(start.Body.Bytes(), &started))
			if started["frame_target"] != target.provider+":"+target.model {
				t.Fatalf("wrong target %v", started)
			}
			id := started["live_id"].(string)
			record, _ := srv.lookupLiveSession(id)
			voice.events <- live.Event{Kind: live.EventDelegationCreated, DelegationID: "visual-id", Text: "[view] What is this?"}
			waitForLiveEvent(t, record, "live.frames_requested")
			var buf bytes.Buffer
			must.NoErr(t, jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 8, 8)), nil))
			frame := base64.StdEncoding.EncodeToString(buf.Bytes())
			for _, event := range liveEventSnapshot(record) {
				if event.Type != "live.frames_requested" {
					continue
				}
				body, err := json.Marshal(map[string]any{"session_id": "visual", "delegation_id": "visual-id", "request_id": event.Data["request_id"], "frames": []string{frame}})
				must.NoErr(t, err)
				response := webtest.Serve(srv.handleLiveSessionByID, webtest.JSON("POST", "/v1/live/sessions/"+id+"/frames", string(body)))
				webtest.Status(t, response, http.StatusNoContent)
			}
			await := func(id string) {
				waitForLiveCondition(t, "completed delegation "+id, func() bool {
					for _, ev := range liveEventSnapshot(record) {
						if ev.Type == liveEventDelegation && ev.Data["delegation_id"] == id && ev.Data["state"] == string(live.DelegationDone) {
							return true
						}
					}
					return false
				})
			}
			await("visual-id")
			voice.events <- live.Event{Kind: live.EventDelegationCreated, DelegationID: "next-id", Text: "What time is it?"}
			await("next-id")
			if len(provider.Requests) != 2 {
				t.Fatalf("got %d provider requests", len(provider.Requests))
			}
			count := 0
			for i, req := range provider.Requests {
				for _, m := range req.Messages {
					for _, p := range m.Parts {
						if p.Type == core.PartImage {
							if i != 0 || !p.Ephemeral || p.ImageData == nil || p.ImageData.Base64 != frame {
								t.Fatalf("unexpected frame in turn %d", i)
							}
							count++
						}
					}
				}
			}
			if count != 1 {
				t.Fatalf("agent saw %d images, want 1", count)
			}
			saved, err := store.GetMessages(ctx, "visual", 50, 0)
			must.NoErr(t, err)
			if len(saved) == 0 {
				t.Fatal("expected a saved transcript")
			}
			for _, m := range saved {
				for _, part := range m.ToLLMMessage().Parts {
					if part.Type == core.PartImage {
						t.Fatal("snapshot persisted in transcript")
					}
				}
			}
		})
	}
}

func TestLiveFramesRequireOptInAndMatchingProvider(t *testing.T) {
	for _, tc := range []struct {
		name                                string
		enabled, client, supports, remapped bool
	}{
		{name: "disabled", supports: true},
		{name: "legacy browser", enabled: true},
		{name: "client-owned delegation", enabled: true, supports: true, client: true},
		{name: "remapped provider", enabled: true, supports: true, remapped: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _, store := newVoiceHandoverTestServer(t, "claude-bin", "opus", false)
			srv.cfgRef.Live.Video.Frames = tc.enabled
			if tc.remapped {
				srv.cfgRef.Providers["claude-bin"] = config.ProviderConfig{Type: config.ProviderTypeOpenAI}
			}
			must.NoErr(t, store.Create(t.Context(), &session.Session{ID: "bound", Provider: "claude-bin", ProviderKey: "claude-bin", Model: "opus", Mode: session.ModeChat, Origin: session.OriginWeb}))
			srv.liveProviderFactory = func(config.LiveConfig) (live.Provider, error) {
				return &stubLiveProvider{session: &stubLiveSession{events: make(chan live.Event, 16), closed: make(chan struct{})}}, nil
			}
			t.Cleanup(func() { srv.closeLiveSessions(context.Background()) })
			request := liveStartRequest{SDP: "v=0", SessionID: "bound", FrameHandover: tc.supports}
			if tc.client {
				request.DelegationMode = "client"
			}
			body, err := json.Marshal(request)
			must.NoErr(t, err)
			rr := webtest.Serve(srv.handleLiveSessions, webtest.JSON("POST", "/v1/live/sessions", string(body)))
			webtest.Status(t, rr, http.StatusOK)
			if bytes.Contains(rr.Body.Bytes(), []byte("frame_target")) {
				t.Fatal("ineligible call offered snapshots")
			}
		})
	}
}
