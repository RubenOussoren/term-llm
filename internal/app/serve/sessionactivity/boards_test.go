package sessionactivity

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/term-llm/term-llm/internal/linkeddevices"
	"github.com/term-llm/term-llm/internal/swarm"
	"github.com/term-llm/term-llm/internal/testutil/must"
	"github.com/term-llm/term-llm/internal/testutil/webtest"
)

func activityBoardPlan() swarm.Plan {
	return swarm.Plan{
		Members: []swarm.Member{{ID: "w01", Agent: "developer", Prompt: "secret assignment"}},
		Tools:   []swarm.Definition{{Name: "board_post"}},
	}
}

func TestActivitySwarmBoardSnapshot(t *testing.T) {
	var history swarm.BoardHistory
	lookups := 0
	handler := Handler{Store: activityStore(t), Children: testChildren, Boards: func(id string) *swarm.BoardHistory {
		if id != "parent" {
			t.Fatalf("unexpected board scope %q", id)
		}
		lookups++
		return &history
	}}
	request := httptest.NewRequest(http.MethodGet, "/v1/sessions/parent/activity", nil)
	_, empty := requestActivity(t, handler, request)
	if strings.Contains(empty.Body.String(), `"swarm_boards"`) {
		t.Fatalf("empty summaries should be omitted: %s", empty.Body)
	}

	board := swarm.NewBoard()
	workers := activityBoardPlan()
	finish := history.Start("parent", "Review activity", workers, board)
	finishChild := history.Start("child", "private child board", workers, swarm.NewBoard())
	defer finishChild()
	_, err := board.Post("system", "private roster")
	must.NoErr(t, err)
	_, err = board.Post("w01", "worker message")
	must.NoErr(t, err)
	snapshot, response := requestActivity(t, handler, request)
	if len(snapshot.SwarmBoards) != 1 {
		t.Fatalf("expected one board in the exact session scope: %+v", snapshot.SwarmBoards)
	}
	summary := snapshot.SwarmBoards[0]
	if summary.ID == "" || summary.Label != "Review activity" || summary.Workers != 1 || summary.PostCount != 1 || summary.StartedAt <= 0 || summary.EndedAt != 0 {
		t.Fatalf("unexpected board summary: %+v", summary)
	}
	for _, excluded := range []string{`"posts"`, `"ended_at"`, "worker message", "private roster", "secret assignment", "private child board"} {
		if strings.Contains(response.Body.String(), excluded) {
			t.Fatalf("activity snapshot disclosed %q: %s", excluded, response.Body)
		}
	}
	etag := response.Header().Get("ETag")
	if etag == "" || etag == empty.Header().Get("ETag") {
		t.Fatalf("expected a new ETag after starting the board, got %q", etag)
	}
	request.Header.Set("If-None-Match", etag)
	unchanged := httptest.NewRecorder()
	handler.ServeSession(unchanged, request, "parent")
	webtest.Status(t, unchanged, http.StatusNotModified, "unchanged activity")
	_, err = board.Post("w01", "new worker message")
	must.NoErr(t, err)
	updated, changed := requestActivity(t, handler, request)
	if changed.Header().Get("ETag") == etag || updated.SwarmBoards[0].PostCount != 2 {
		t.Fatalf("board post did not update activity: %s", changed.Body)
	}
	request.Header.Set("If-None-Match", changed.Header().Get("ETag"))
	finish()
	ended, changed := requestActivity(t, handler, request)
	if ended.SwarmBoards[0].EndedAt < summary.StartedAt || changed.Header().Get("ETag") == request.Header.Get("If-None-Match") {
		t.Fatalf("board completion did not update activity: %s", changed.Body)
	}

	before := lookups
	request.Header.Set("If-None-Match", changed.Header().Get("ETag"))
	linked := linkeddevices.WithDevicePrincipal(request, linkeddevices.DevicePrincipal{DeviceID: "phone", Scope: linkeddevices.ScopeWebV1})
	_, restricted := requestActivity(t, handler, linked)
	if lookups != before || strings.Contains(restricted.Body.String(), `"swarm_boards"`) {
		t.Fatalf("linked activity consulted or disclosed the board: %s", restricted.Body)
	}
}

func TestActivitySwarmBoardDetail(t *testing.T) {
	var history swarm.BoardHistory
	board := swarm.NewBoard()
	finish := history.Start("parent", "Review activity", activityBoardPlan(), board)
	defer finish()
	summaries := history.Summaries("parent")
	if len(summaries) != 1 {
		t.Fatalf("expected one board, got %+v", summaries)
	}
	id := summaries[0].ID
	store := activityStore(t)
	lookups := 0
	handler := Handler{Store: store, Boards: func(string) *swarm.BoardHistory { lookups++; return &history }}
	request := httptest.NewRequest(http.MethodGet, "/v1/sessions/parent/activity/swarm-boards/"+id, nil)
	read := func() (swarm.SwarmBoardDetail, *httptest.ResponseRecorder) {
		t.Helper()
		response := httptest.NewRecorder()
		handler.ServeBoard(response, request, "parent", id)
		webtest.Status(t, response, http.StatusOK, "board detail")
		var detail swarm.SwarmBoardDetail
		must.NoErr(t, json.Unmarshal(response.Body.Bytes(), &detail))
		return detail, response
	}
	if empty, response := read(); empty.Posts == nil || len(empty.Posts) != 0 {
		t.Fatalf("expected an empty array: %s", response.Body)
	}
	_, err := board.Post("system", "private roster")
	must.NoErr(t, err)
	first, err := board.Post("w01", "first message")
	must.NoErr(t, err)
	second, err := board.Post("w01", "second message")
	must.NoErr(t, err)
	detail, response := read()
	if detail.ID != id || detail.PostCount != 2 || len(detail.Posts) != 2 || detail.Posts[0].ID != first || detail.Posts[1].ID != second {
		t.Fatalf("unexpected board detail: %s", response.Body)
	}
	post := detail.Posts[0]
	if post.From != "w01" || post.Agent != "developer" || post.Message != "first message" || post.CreatedAt < detail.StartedAt || strings.Contains(response.Body.String(), "private roster") {
		t.Fatalf("unexpected post projection: %s", response.Body)
	}
	if response.Header().Get("Cache-Control") != "private, no-store" || response.Header().Get("ETag") != "" {
		t.Fatalf("details must not be cached: %v", response.Header())
	}

	for _, tc := range []struct {
		name, method, scope, boardID string
		linked, noStore, unavailable bool
		status, reads                int
	}{
		{name: "linked", method: http.MethodGet, scope: "parent", boardID: id, linked: true, status: http.StatusForbidden},
		{name: "method", method: http.MethodPost, scope: "parent", boardID: id, status: http.StatusMethodNotAllowed},
		{name: "malformed", method: http.MethodGet, scope: "parent", boardID: "foo/bar", status: http.StatusNotFound},
		{name: "too long", method: http.MethodGet, scope: "parent", boardID: strings.Repeat("a", 161), status: http.StatusNotFound},
		{name: "missing session", method: http.MethodGet, scope: "missing", boardID: id, status: http.StatusNotFound},
		{name: "missing store", method: http.MethodGet, scope: "parent", boardID: id, noStore: true, status: http.StatusNotFound},
		{name: "missing history", method: http.MethodGet, scope: "parent", boardID: id, unavailable: true, status: http.StatusNotFound},
		{name: "different session", method: http.MethodGet, scope: "child", boardID: id, status: http.StatusNotFound, reads: 1},
		{name: "missing board", method: http.MethodGet, scope: "parent", boardID: "unknown", status: http.StatusNotFound, reads: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := lookups
			request := httptest.NewRequest(tc.method, "/activity/swarm-boards/", nil)
			if tc.linked {
				request = linkeddevices.WithDevicePrincipal(request, linkeddevices.DevicePrincipal{DeviceID: "phone", Scope: linkeddevices.ScopeWebV1})
			}
			handler := handler
			if tc.noStore {
				handler.Store = nil
			}
			if tc.unavailable {
				handler.Boards = func(string) *swarm.BoardHistory { return nil }
			}
			response := httptest.NewRecorder()
			handler.ServeBoard(response, request, tc.scope, tc.boardID)
			webtest.Status(t, response, tc.status, "board detail")
			if lookups-before != tc.reads || strings.Contains(response.Body.String(), "first message") {
				t.Fatalf("unexpected board lookup or disclosure: %d reads, %s", lookups-before, response.Body)
			}
			if tc.status == http.StatusMethodNotAllowed && response.Header().Get("Allow") != http.MethodGet {
				t.Fatalf("unexpected allowed methods: %v", response.Header())
			}
		})
	}
	must.NoErr(t, store.Delete(context.Background(), "parent"))
	denied := httptest.NewRecorder()
	handler.ServeBoard(denied, request, "parent", id)
	webtest.Status(t, denied, http.StatusNotFound, "deleted session")
}
