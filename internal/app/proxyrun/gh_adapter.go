package proxyrun

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/term-llm/term-llm/internal/app/proxy/forwardhttp"
	"github.com/term-llm/term-llm/internal/app/proxy/pathpolicy"
)

var (
	errGHProxyAuth       = errors.New("proxy auth rejected")
	errGHRedirectRefused = errors.New("upstream redirect refused")
)

// newGHAdapter builds a local HTTP handler for `gh` over a private Unix socket.
// Caller supplies a validated canonical relay root (no trailing slash) and
// scoped proxy client token; the returned cleanup closes idle connections.
func newGHAdapter(root, token string) (http.Handler, func(), error) {
	target, err := url.Parse(root)
	if err != nil || target.Scheme == "" || target.Host == "" || token == "" {
		return nil, nil, errors.New("invalid GitHub relay root or token")
	}
	transport := &http.Transport{
		Proxy:                  nil, // Never inherit ambient HTTP_PROXY/HTTPS_PROXY.
		DialContext:            (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
		DisableCompression:     true,
		ForceAttemptHTTP2:      true,
		TLSHandshakeTimeout:    15 * time.Second,
		ExpectContinueTimeout:  1 * time.Second,
		IdleConnTimeout:        90 * time.Second,
		MaxResponseHeaderBytes: 1 << 20,
	}
	proxy := &httputil.ReverseProxy{
		Transport: transport,
		ErrorLog:  log.New(io.Discard, "", 0),
		Rewrite: func(pr *httputil.ProxyRequest) {
			// Preserve the exact GitHub query for validation by the relay. Rewrite
			// has already stripped hop-by-hop and Connection-nominated headers.
			pr.SetURL(target)
			pr.Out.URL.RawQuery = pr.In.URL.RawQuery
			pr.Out.URL.ForceQuery = pr.In.URL.ForceQuery
			pr.Out.Trailer = nil
			forwardhttp.StripHeaders(pr.Out.Header, "Authorization", "X-Api-Key", "Api-Key", "X-Goog-Api-Key")
			for k := range pr.Out.Header {
				lower := strings.ToLower(k)
				if strings.HasPrefix(lower, "x-forwarded-") || strings.HasPrefix(lower, "proxy-") {
					delete(pr.Out.Header, k)
				}
			}
			pr.Out.Header.Set("Authorization", "Bearer "+token)
			pr.Out.Header.Set("X-Term-LLM-Proxy-App", "gh")
		},
		ModifyResponse: func(resp *http.Response) error {
			if resp.StatusCode == http.StatusUnauthorized && strings.TrimSpace(resp.Header.Get("X-Term-LLM-Proxy-Request-ID")) == "" {
				return errGHProxyAuth
			}
			if isGHRefusedRedirect(resp) {
				return errGHRedirectRefused
			}
			for _, name := range []string{"Set-Cookie", "Cookie", "Authorization", "Proxy-Authenticate", "Proxy-Authorization"} {
				resp.Header.Del(name)
			}
			if resp.StatusCode == http.StatusNotModified {
				resp.Header.Del("Location")
			}
			resp.Trailer = nil
			resp.Body = &noTrailerBody{ReadCloser: resp.Body, resp: resp}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			switch {
			case errors.Is(err, errGHProxyAuth):
				writeGHError(w, r, http.StatusForbidden, "term-llm proxy rejected authentication; check your proxy token and client grant")
			case errors.Is(err, errGHRedirectRefused):
				writeGHError(w, r, http.StatusBadGateway, "upstream redirect was refused by the term-llm GitHub proxy; redirects are not followed")
			case errors.Is(r.Context().Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded):
				writeGHError(w, r, http.StatusGatewayTimeout, "request to the term-llm GitHub proxy timed out")
			case errors.Is(r.Context().Err(), context.Canceled) || errors.Is(err, context.Canceled):
				writeGHError(w, r, http.StatusServiceUnavailable, "request to the term-llm GitHub proxy was canceled")
			default:
				writeGHError(w, r, http.StatusBadGateway, "could not reach the term-llm GitHub proxy; verify that the proxy is running and reachable")
			}
		},
	}

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status, msg := rejectGHRequest(r); status != 0 {
			writeGHError(w, r, status, msg)
			return
		}
		proxy.ServeHTTP(w, r)
	})
	return handler, transport.CloseIdleConnections, nil
}

func rejectGHRequest(r *http.Request) (int, string) {
	if strings.EqualFold(r.Method, http.MethodConnect) || strings.EqualFold(r.Method, http.MethodTrace) {
		return http.StatusMethodNotAllowed, "HTTP method is not allowed by the term-llm GitHub proxy"
	}
	if len(r.Header.Values("Upgrade")) > 0 || forwardhttp.HasConnectionToken(r.Header, "upgrade") {
		return http.StatusBadRequest, "protocol upgrades are not allowed by the term-llm GitHub proxy"
	}
	if r.URL.IsAbs() || r.URL.Host != "" || r.URL.Opaque != "" || r.URL.User != nil {
		return http.StatusBadRequest, "the GitHub proxy requires an origin-form request target"
	}
	if !strings.EqualFold(r.Host, "api.github.com") && !strings.EqualFold(r.Host, "api.github.com:443") {
		return http.StatusForbidden, "the GitHub proxy only allows api.github.com"
	}
	if strings.HasPrefix(r.URL.Path, "//") || !pathpolicy.Safe(r.URL.EscapedPath()) {
		return http.StatusBadRequest, "the GitHub proxy refused an unsafe request path"
	}
	return 0, ""
}

func isGHRefusedRedirect(resp *http.Response) bool {
	for _, v := range resp.Header.Values("X-Term-LLM-Proxy-Redirect") {
		if strings.EqualFold(strings.TrimSpace(v), "refused") {
			return true
		}
	}
	return resp.StatusCode >= 300 && resp.StatusCode <= 399 && resp.StatusCode != http.StatusNotModified
}

func writeGHError(w http.ResponseWriter, r *http.Request, status int, message string) {
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_ = json.NewEncoder(w).Encode(map[string]string{"message": message})
	}
}

// Transport can populate the trailer map again when the body reaches EOF.
type noTrailerBody struct {
	io.ReadCloser
	resp *http.Response
}

func (b *noTrailerBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err == io.EOF {
		b.resp.Trailer = nil
	}
	return n, err
}
