package voicehandover

import (
	"bytes"
	"encoding/base64"
	json "encoding/json/v2"
	"errors"
	"image/jpeg"
	"net/http"
	"strings"
)

const (
	maxFrames         = 3
	maxFrameBytes     = 256 << 10
	maxFrameDimension = 960
	maxFrameBody      = maxFrames*((maxFrameBytes+2)/3*4) + 4096
)

type frameUpload struct {
	Session    string   `json:"session_id"`
	Delegation string   `json:"delegation_id"`
	Token      string   `json:"request_id"`
	Frames     []string `json:"frames"`
}

// Upload accepts one response to an outstanding request. An explicit empty
// array declines the request without waiting for its deadline.
func (t *FrameTracker) Upload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	p := t.reserve()
	if p == nil {
		w.WriteHeader(http.StatusConflict)
		return
	}
	var u frameUpload
	status := readFrameUpload(w, r, p, &u)
	t.mu.Lock()
	p.uploading = false
	if status == http.StatusNoContent {
		if t.pending != p || p.ctx.Err() != nil || r.Context().Err() != nil {
			status = http.StatusConflict
		} else {
			p.frames = u.Frames
			close(p.ready)
		}
	}
	t.mu.Unlock()
	w.WriteHeader(status)
}

// Reserve before reading the body so concurrent uploads cannot multiply the
// decode budget. Never hold the tracker lock over network I/O or JPEG work.
func (t *FrameTracker) reserve() *frameRequest {
	t.mu.Lock()
	defer t.mu.Unlock()
	p := t.pending
	if p == nil || p.uploading || p.frames != nil || p.ctx.Err() != nil {
		return nil
	}
	p.uploading = true
	return p
}

func readFrameUpload(w http.ResponseWriter, r *http.Request, p *frameRequest, u *frameUpload) int {
	body := http.MaxBytesReader(w, r.Body, maxFrameBody)
	if err := json.UnmarshalRead(body, u, json.RejectUnknownMembers(true)); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return http.StatusRequestEntityTooLarge
		}
		return http.StatusBadRequest
	}
	if p.ctx.Err() != nil || r.Context().Err() != nil || u.Session != p.session || u.Delegation != p.delegation || u.Token != p.token {
		return http.StatusConflict
	}
	if u.Frames == nil || len(u.Frames) > maxFrames {
		return http.StatusBadRequest
	}
	for _, frame := range u.Frames {
		if !validJPEG(frame) {
			return http.StatusBadRequest
		}
	}
	return http.StatusNoContent
}

func validJPEG(frame string) bool {
	if len(frame) > base64.StdEncoding.EncodedLen(maxFrameBytes) || strings.ContainsAny(frame, "\r\n") {
		return false
	}
	data, err := base64.StdEncoding.Strict().DecodeString(frame)
	if err != nil || len(data) > maxFrameBytes || !bytes.HasSuffix(data, []byte{0xff, 0xd9}) {
		return false
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxFrameDimension || cfg.Height > maxFrameDimension {
		return false
	}
	// A valid header alone does not establish that the entire frame decodes.
	_, err = jpeg.Decode(bytes.NewReader(data))
	return err == nil
}
