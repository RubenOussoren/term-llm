//go:build !js

package serve

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/term-llm/term-llm/internal/app/serve/sessionactivity"
	"github.com/term-llm/term-llm/internal/llm/mockprovider"
	"github.com/term-llm/term-llm/internal/session"
	"github.com/term-llm/term-llm/internal/swarm"
	"github.com/term-llm/term-llm/internal/testutil/must"
	"github.com/term-llm/term-llm/internal/testutil/webtest"
)

func TestSessionActivitySwarmBoard(t *testing.T) {
	f := newChildRunFixtureWithTools(t, true, "spawn_agent,spawn_script")
	f.srv.responseRuns = newServeResponseRunManager()
	t.Cleanup(f.srv.responseRuns.Close)

	const label = "Implement /inspect tool definitions"
	messages := []string{"Private worker handoff", "Second worker handoff\nwith another line"}
	provider := mockprovider.NewMockProvider("debug").
		AddToolCall("post-first", "board_post", map[string]any{"message": messages[0]}).
		AddToolCall("post-second", "board_post", map[string]any{"message": messages[1]}).
		AddTextResponse("finished")
	f.env.runtime.spawnRunner.SetChildRunObserver(&childAskUserToolObserver{
		host: f.srv.ensureChildRuns(), providers: map[string]*mockprovider.MockProvider{"inspect": provider},
	})

	started := time.Now().UnixMilli()
	eng := f.env.Engine()
	result, err := eng.ExecCodeMode(f.ctx, `return await swarm.run({label:'`+label+`',agents:[{agent:'drill-child',prompt:'inspect'}]})`, 10*time.Second, 0)
	must.NoErr(t, err)
	var output strings.Builder
	for {
		for _, part := range result.Parts {
			output.WriteString(part.Text)
		}
		if result.Status != "yielded" && result.Status != "running" {
			break
		}
		result, err = eng.WaitCodeMode(f.ctx, result.CellID, 10*time.Second, 0)
		must.NoErr(t, err)
	}
	ended := time.Now().UnixMilli()
	if result.Status != "completed" {
		t.Fatalf("cell failed: %+v", result)
	}
	var receipt struct {
		Members    []swarm.Result
		BoardPosts int `json:"board_posts"`
	}
	must.NoErr(t, json.Unmarshal([]byte(output.String()), &receipt))
	if len(receipt.Members) != 1 || receipt.Members[0].Status != "completed" || receipt.Members[0].Output != "finished" || receipt.BoardPosts != len(messages) {
		t.Fatalf("unexpected swarm receipt: %s", output.String())
	}

	get := func(path string) *httptest.ResponseRecorder {
		return webtest.Serve(f.srv.handleSessionByID, httptest.NewRequest(http.MethodGet, path, nil))
	}
	activityPath := "/v1/sessions/" + f.parent.ID + "/activity"
	response := get(activityPath)
	webtest.Status(t, response, http.StatusOK, "parent activity")
	var activity sessionactivity.SessionActivityResponse
	must.NoErr(t, json.Unmarshal(response.Body.Bytes(), &activity))
	if len(activity.SwarmBoards) != 1 {
		t.Fatalf("expected one board summary: %s", response.Body.String())
	}
	summary := activity.SwarmBoards[0]
	if summary.ID == "" || summary.Label != label || summary.Workers != 1 || summary.PostCount != len(messages) ||
		summary.StartedAt < started || summary.EndedAt < summary.StartedAt || summary.EndedAt > ended {
		t.Fatalf("unexpected completed swarm summary: %+v", summary)
	}

	boardPath := "/swarm-boards/" + summary.ID
	detailResponse := get(activityPath + boardPath)
	webtest.Status(t, detailResponse, http.StatusOK, "board detail")
	var detail swarm.SwarmBoardDetail
	must.NoErr(t, json.Unmarshal(detailResponse.Body.Bytes(), &detail))
	if detail.SwarmBoardSummary != summary || len(detail.Posts) != len(messages) {
		t.Fatalf("unexpected board detail: %+v", detail)
	}
	for i, post := range detail.Posts {
		if post.From != "w01" || post.Agent != "drill-child" || post.Message != messages[i] || post.ID <= 0 ||
			post.CreatedAt < summary.StartedAt || post.CreatedAt > summary.EndedAt ||
			(i > 0 && (post.ID <= detail.Posts[i-1].ID || post.CreatedAt < detail.Posts[i-1].CreatedAt)) {
			t.Fatalf("unexpected worker post %d: %+v", i, post)
		}
		encoded, err := json.Marshal(post.Message)
		must.NoErr(t, err)
		if strings.Contains(output.String(), string(encoded)) || bytes.Contains(response.Body.Bytes(), encoded) {
			t.Fatalf("worker post %d leaked outside board detail", i)
		}
	}
	if bytes.Contains(response.Body.Bytes(), []byte(`"posts":`)) {
		t.Fatalf("activity must not embed board posts: %s", response.Body.String())
	}

	other := &session.Session{ID: "other-session", Provider: "debug", Model: "fast", Mode: session.ModeChat}
	must.NoErr(t, f.store.Create(f.ctx, other))
	otherPath := "/v1/sessions/" + other.ID + "/activity"
	otherResponse := get(otherPath)
	webtest.Status(t, otherResponse, http.StatusOK, "unrelated session activity")
	if bytes.Contains(otherResponse.Body.Bytes(), []byte(`"swarm_boards"`)) {
		t.Fatalf("unrelated session must omit boards: %s", otherResponse.Body.String())
	}
	webtest.Status(t, get(otherPath+boardPath), http.StatusNotFound, "unrelated session board detail")
}
