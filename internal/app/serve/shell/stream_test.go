package shell

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/term-llm/term-llm/internal/testutil/must"
)

type streamHost struct{ Host }

func (streamHost) ShellSessionExists(string) bool { return true }

func (streamHost) ShellContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithCancel(ctx)
}

func (streamHost) ShellCollaborationSnapshot(context.Context, string, *Shell) CollaborationSnapshot {
	return CollaborationSnapshot{}
}

type repaintingProcess struct {
	recordingServeShellProcess
	repaints chan struct{}
}

func (p *repaintingProcess) Repaint() error {
	p.repaints <- struct{}{}
	return nil
}

// hookWriter calls onReady between the ready event and the first output.
type hookWriter struct {
	*httptest.ResponseRecorder
	onReady func()
}

func (w *hookWriter) Write(data []byte) (int, error) {
	if w.onReady != nil && strings.HasPrefix(string(data), "event: ready") {
		w.onReady()
		w.onReady = nil
	}
	return w.ResponseRecorder.Write(data)
}

func streamShell(t *testing.T, shell *Shell, onReady func(), until func(cancel func())) string {
	t.Helper()
	manager := NewManager(time.Minute, nil)
	t.Cleanup(manager.Close)
	manager.Adopt("session", shell)
	endpoints := NewEndpoints(manager)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	request := httptest.NewRequest(http.MethodGet, "/shell/stream?offset=0&shell_id="+shell.ID(), nil).WithContext(ctx)
	writer := &hookWriter{ResponseRecorder: httptest.NewRecorder(), onReady: onReady}
	done := make(chan struct{})
	go func() {
		defer close(done)
		endpoints.handleShellStream(streamHost{}, writer, request, "session")
	}()
	until(cancel)
	<-done
	return writer.Body.String()
}

func TestStreamRepaintsWhenFirstCatchUpIsCut(t *testing.T) {
	shell := NewShell("sh_test", "session", t.TempDir())
	process := &repaintingProcess{repaints: make(chan struct{}, 8)}
	shell.SetProcess(process)
	shell.AppendOutput([]byte("\x1b[?1049h" + strings.Repeat("a", ReplayBytes/2)))
	streamShell(t, shell, func() {
		shell.AppendOutput([]byte(strings.Repeat("b", ReplayBytes)))
	}, func(cancel func()) {
		defer cancel()
		select {
		case <-process.repaints:
		case <-time.After(5 * time.Second):
			t.Error("a screen cut during the first catch-up was not repainted")
		}
	})
}

func TestStreamReportsOutputDeliveredToEarlierTerminals(t *testing.T) {
	shell := NewShell("sh_test", "session", t.TempDir())
	shell.SetProcess(&recordingServeShellProcess{})
	delivered := func() int64 {
		t.Helper()
		body := streamShell(t, shell, nil, func(cancel func()) {
			defer cancel()
			deadline := time.Now().Add(5 * time.Second)
			for shell.deliveredOffset() < shell.nextOffset && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
		})
		_, data, _ := strings.Cut(body, "data: ")
		data, _, _ = strings.Cut(data, "\n")
		var ready struct {
			Delivered int64 `json:"delivered_offset"`
		}
		must.NoErr(t, json.Unmarshal([]byte(data), &ready))
		return ready.Delivered
	}
	shell.AppendOutput([]byte("before"))
	if got := delivered(); got != 0 {
		t.Fatalf("first terminal: delivered = %d, want 0", got)
	}
	shell.AppendOutput([]byte("while detached"))
	if got := delivered(); got != int64(len("before")) {
		t.Fatalf("second terminal: delivered = %d, want %d", got, len("before"))
	}
}

// failingFlushWriter accepts output into a buffer that never reaches the browser.
type failingFlushWriter struct {
	*httptest.ResponseRecorder
}

func (w failingFlushWriter) FlushError() error {
	if strings.Contains(w.Body.String(), "event: output") {
		return errors.New("connection closed")
	}
	return nil
}

func TestStreamDoesNotCountUnflushedOutputAsDelivered(t *testing.T) {
	shell := NewShell("sh_test", "session", t.TempDir())
	shell.SetProcess(&recordingServeShellProcess{})
	shell.AppendOutput([]byte("query"))
	manager := NewManager(time.Minute, nil)
	t.Cleanup(manager.Close)
	manager.Adopt("session", shell)
	endpoints := NewEndpoints(manager)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	request := httptest.NewRequest(http.MethodGet, "/shell/stream?offset=0&shell_id=sh_test", nil).WithContext(ctx)
	endpoints.handleShellStream(streamHost{}, failingFlushWriter{httptest.NewRecorder()}, request, "session")
	if ctx.Err() != nil {
		t.Fatal("stream continued after a failed flush")
	}
	if got := shell.deliveredOffset(); got != 0 {
		t.Fatalf("delivered = %d, want 0", got)
	}
}
