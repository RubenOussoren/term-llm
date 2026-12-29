package serve

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/term-llm/term-llm/internal/config"
	"github.com/term-llm/term-llm/internal/linkeddevices"
	"github.com/term-llm/term-llm/internal/live"
	"github.com/term-llm/term-llm/internal/session"
	"github.com/term-llm/term-llm/internal/testutil/must"
	"github.com/term-llm/term-llm/internal/testutil/webtest"
)

// A delegated turn skips the Responses handler, so the call's start request
// decides whether it may use agent history, under the typed Web turn's rule.
func TestOwnerRecallLiveEntry(t *testing.T) {
	const uiHeader = "X-Term-LLM-UI-Version"
	for _, tc := range []struct {
		name           string
		optedIn, noUI  bool
		linked, shared bool
		want           bool
	}{
		{name: "owner", optedIn: true, want: true},
		{name: "tools alone"},
		{name: "not the Web UI", optedIn: true, noUI: true},
		{name: "linked device", optedIn: true, linked: true},
		{name: "identity-aware host", optedIn: true, shared: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			srv, p := newRecallEntryServer(t, "ada", tc.optedIn)
			scriptHistoryLookup(p, tc.want)
			voice := &stubLiveSession{events: make(chan live.Event, 16), closed: make(chan struct{})}
			srv.shutdownCh = make(chan struct{})
			srv.cfgRef.Live = config.LiveConfig{Enabled: true, Provider: config.LiveProviderChatGPT}
			srv.liveProviderFactory = func(config.LiveConfig) (live.Provider, error) { return &stubLiveProvider{session: voice}, nil }
			t.Cleanup(func() { srv.closeLiveSessions(context.Background()) })
			if tc.shared {
				srv.cfg.identityHeader = "Remote-User"
			}
			chat := &session.Session{ID: session.NewID(), Agent: "ada", Origin: session.OriginWeb, Mode: session.ModeChat, ProviderKey: "mock", Model: "test-model", CompactionSeq: -1}
			must.NoErr(t, srv.store.Create(ctx, chat))

			req := httptest.NewRequest(http.MethodPost, "/v1/live/sessions", strings.NewReader(`{"sdp":"v=0\r\na=offer\r\n","session_id":"`+chat.ID+`"}`))
			if !tc.noUI {
				req.Header.Set(uiHeader, "test")
			}
			if tc.linked {
				req = linkeddevices.WithDevicePrincipal(req, linkeddevices.DevicePrincipal{DeviceID: "peer", Scope: linkeddevices.ScopeWebV1, Lifetime: ctx})
			}
			rr := webtest.Serve(srv.handleLiveSessions, req)
			if rr.Code/100 != 2 {
				t.Fatalf("start: %d %s", rr.Code, rr.Body.String())
			}
			var started struct {
				LiveID string `json:"live_id"`
			}
			must.NoErr(t, json.Unmarshal(rr.Body.Bytes(), &started))
			record, ok := srv.lookupLiveSession(started.LiveID)
			if !ok {
				t.Fatal("call was not registered")
			}
			d := &serveLiveDelegator{server: srv, live: record}
			must.NoErr(t, d.Run(ctx, live.DelegationRequest{ID: "d1", Input: "what was for dinner?"}, func(live.DelegationChunk) {}))
			checkHistoryLookup(t, p, tc.want)
		})
	}
}
