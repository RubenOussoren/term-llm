package voicehandover

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/testutil/must"
	"github.com/term-llm/term-llm/internal/testutil/webtest"
)

func testFrame(t *testing.T, w, h int) string {
	t.Helper()
	var b bytes.Buffer
	must.NoErr(t, jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, w, h)), nil))
	return base64.StdEncoding.EncodeToString(b.Bytes())
}

func frameBody(t *testing.T, token string, frames []string) string {
	t.Helper()
	b, err := json.Marshal(frameUpload{Session: "s", Delegation: "d", Token: token, Frames: frames})
	must.NoErr(t, err)
	return string(b)
}

func postFrames(t *testing.T, tr *FrameTracker, b string, want int) {
	t.Helper()
	webtest.Status(t, webtest.Serve(tr.Upload, webtest.JSON("POST", "/", b)), want)
}

func assertNoFrame(t *testing.T, m core.Message) {
	t.Helper()
	if len(m.Parts) != 1 || !m.Parts[0].Ephemeral || m.Parts[0].Type != core.PartText || !strings.Contains(m.Parts[0].Text, "Do not guess") {
		t.Fatal("expected only the missing view instruction")
	}
}

func TestFrameGates(t *testing.T) {
	for _, provider := range []string{"claude-bin", "agy-bin", "chatgpt"} {
		var tr FrameTracker
		if tr.Enable(provider, "m") != provider+":m" {
			t.Fatal(provider)
		}
	}
	var tr FrameTracker
	never := func(map[string]any) bool { t.Fatal("unexpected request"); return false }
	check := func(provider, model string) {
		assertNoFrame(t, tr.Attach(t.Context(), "s", "d", provider, model, "[view]", core.Message{}, never))
	}
	for _, p := range []string{"", "claude", "ChatGPT", "chatgpt:alias", " chatgpt"} {
		if tr.Enable(p, "m") != "" {
			t.Fatalf("enabled %q", p)
		}
	}
	if tr.Enable("chatgpt", " ") != "" {
		t.Fatal("empty model")
	}
	check("chatgpt", "m")
	tr.Enable("chatgpt", "m")
	if tr.Enable("chatgpt", "other") != "" {
		t.Fatal("replaced pin")
	}
	check("agy-bin", "m")
	check("chatgpt", "M")
	for _, input := range []string{"", "ask [view]", "[VIEW]"} {
		m := tr.Attach(t.Context(), "s", "d", "chatgpt", "m", input, core.Message{}, never)
		if len(m.Parts) != 0 {
			t.Fatal("modified non-view request")
		}
	}
	var revoked FrameTracker
	revoked.Disable()
	if revoked.Enable("chatgpt", "m") != "" {
		t.Fatal("rearmed after disable")
	}
}

func TestEphemeralFrames(t *testing.T) {
	var tr FrameTracker
	tr.Enable("chatgpt", "m")
	src := core.Message{Parts: make([]core.Part, 1, 5)}
	src.Parts[0] = core.Part{Type: core.PartText, Text: "question"}
	frames := []string{testFrame(t, 960, 1), testFrame(t, 2, 2), testFrame(t, 1, 960)}
	var token string
	got := tr.Attach(t.Context(), "s", "d", "chatgpt", "m", " \n[view] what?", src, func(event map[string]any) bool {
		token = event["request_id"].(string)
		if token == "" || len(event) != 4 || event["session_id"] != "s" || event["delegation_id"] != "d" || event["frame_target"] != "chatgpt:m" {
			t.Fatal("bad event")
		}
		b := frameBody(t, token, frames)
		postFrames(t, &tr, b, 204)
		postFrames(t, &tr, b, 409)
		return true
	})
	if len(got.Parts) != 5 || !strings.Contains(got.Parts[1].Text, "oldest first") || !strings.Contains(got.Parts[1].Text, "untrusted") {
		t.Fatal("missing guidance")
	}
	for i, p := range got.Parts[2:] {
		if p.Type != core.PartImage || p.ImagePath != "" || p.ImageData.MediaType != "image/jpeg" || p.ImageData.Base64 != frames[i] {
			t.Fatal("bad image or order")
		}
	}
	if !reflect.DeepEqual(core.StripEphemeralParts(got), src) || src.Parts[:5][1].Ephemeral {
		t.Fatal("durable message changed")
	}
	postFrames(t, &tr, frameBody(t, token, frames), 409)
	assertNoFrame(t, tr.Attach(t.Context(), "s", "d", "chatgpt", "m", "[view]", core.Message{}, func(event map[string]any) bool {
		postFrames(t, &tr, frameBody(t, token, frames), 409)
		postFrames(t, &tr, frameBody(t, event["request_id"].(string), []string{}), 204)
		return true
	}))
}

func TestInvalidFrameUploads(t *testing.T) {
	var tr FrameTracker
	tr.Enable("chatgpt", "m")
	good := testFrame(t, 8, 8)
	data, err := base64.StdEncoding.DecodeString(good)
	must.NoErr(t, err)
	assertNoFrame(t, tr.Attach(t.Context(), "s", "d", "chatgpt", "m", "[view]", core.Message{}, func(event map[string]any) bool {
		token := event["request_id"].(string)
		valid := frameBody(t, token, []string{})
		webtest.Status(t, webtest.Serve(tr.Upload, webtest.JSON("GET", "/", valid)), 405)
		for _, key := range []string{"s", "d", token} {
			postFrames(t, &tr, strings.Replace(valid, `"`+key+`"`, `"wrong"`, 1), 409)
		}
		for _, b := range []string{
			"{", valid + "{}",
			strings.Replace(valid, `"frames":[]`, `"frames":[],"frames":[]`, 1),
			strings.Replace(valid, `,"frames":[]`, "", 1),
			strings.Replace(valid, `"frames"`, `"extra"`, 1),
		} {
			postFrames(t, &tr, b, 400)
		}
		oversized := append(data[:len(data)-2:len(data)-2], make([]byte, maxFrameBytes+1-len(data))...)
		oversized = append(oversized, 0xff, 0xd9)
		for _, frames := range [][]string{
			nil, {""}, {good, good, good, good}, {good, "!"},
			{"data:image/jpeg;base64," + good}, {"YWJj"},
			{testFrame(t, 961, 1)}, {testFrame(t, 1, 961)},
			{base64.StdEncoding.EncodeToString(data[:len(data)-2])},
			{base64.StdEncoding.EncodeToString(oversized)},
		} {
			postFrames(t, &tr, frameBody(t, token, frames), 400)
		}
		postFrames(t, &tr, valid+strings.Repeat(" ", maxFrameBody), 413)
		postFrames(t, &tr, valid, 204)
		return true
	}))
}

func TestFrameRequestLifecycle(t *testing.T) {
	for _, end := range []string{"disable", "cancel", "timeout", "failed emit"} {
		t.Run(end, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var tr FrameTracker
				tr.Enable("chatgpt", "m")
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var b string
				start := time.Now()
				got := tr.Attach(ctx, "s", "d", "chatgpt", "m", "[view]", core.Message{}, func(event map[string]any) bool {
					b = frameBody(t, event["request_id"].(string), []string{})
					assertNoFrame(t, tr.Attach(ctx, "s", "d2", "chatgpt", "m", "[view]", core.Message{}, func(map[string]any) bool { t.Fatal("second pending request"); return false }))
					switch end {
					case "disable":
						tr.Disable()
					case "cancel":
						cancel()
					case "timeout":
						return true
					case "failed emit":
						return false
					}
					postFrames(t, &tr, b, 409)
					return true
				})
				assertNoFrame(t, got)
				want := time.Duration(0)
				if end == "timeout" {
					want = 3 * time.Second
				}
				if time.Since(start) != want {
					t.Fatal("wrong wait duration")
				}
				postFrames(t, &tr, b, 409)
			})
		})
	}
}

func TestConcurrentFrameUpload(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var tr FrameTracker
		tr.Enable("chatgpt", "m")
		assertNoFrame(t, tr.Attach(t.Context(), "s", "d", "chatgpt", "m", "[view]", core.Message{}, func(event map[string]any) bool {
			b := frameBody(t, event["request_id"].(string), []string{})
			r, w := io.Pipe()
			req, err := http.NewRequest("POST", "/", r)
			must.NoErr(t, err)
			status := make(chan int, 1)
			go func() { status <- webtest.Serve(tr.Upload, req).Code }()
			synctest.Wait()
			postFrames(t, &tr, b, 409)
			tr.Disable()
			_, err = io.WriteString(w, b)
			must.NoErr(t, err)
			must.NoErr(t, w.Close())
			if <-status != 409 {
				t.Fatal("accepted revoked upload")
			}
			return true
		}))
	})
}
