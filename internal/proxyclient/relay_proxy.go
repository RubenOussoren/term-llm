package proxyclient

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"path"
	"strings"
)

func validateRelayProxyToken(label, token, vendorPrefix string) error {
	if !strings.HasPrefix(token, "sk-tlp-") || token == "sk-tlp-" {
		return fmt.Errorf("%s proxy requires a scoped proxy client token (sk-tlp-…)", label)
	}
	return validateNativeToken(label, token, vendorPrefix)
}

func validateRelayProxyURL(label, exampleMount, raw string) (string, error) {
	root, err := canonicalRoot(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("%s proxy URL must be an HTTPS route URL (or loopback HTTP) without userinfo, query or fragment", label)
	}
	u, err := url.Parse(root)
	if err != nil {
		return "", fmt.Errorf("invalid %s proxy URL", label)
	}
	if u.Scheme == "http" {
		host := strings.ToLower(u.Hostname())
		if host != "localhost" && !net.ParseIP(host).IsLoopback() {
			return "", fmt.Errorf("%s proxy URL must use HTTPS unless targeting loopback", label)
		}
	}
	if u.EscapedPath() == "" || u.EscapedPath() == "/" {
		return "", fmt.Errorf("%s proxy URL must include the route mount path (for example %s)", label, exampleMount)
	}
	return root, nil
}

// ValidateGHProxyToken rejects vendor and administrator credentials before launch.
func ValidateGHProxyToken(token string) error {
	if err := validateRelayProxyToken("GitHub", token, "ghp_"); err != nil {
		return err
	}
	for _, r := range token {
		if r > 0x7e {
			return errors.New("GitHub proxy client token contains unsupported characters")
		}
	}
	return nil
}

// ValidateGHProxyURL requires a canonical HTTP relay mount, since the adapter
// appends arbitrary GitHub paths. Check before canonicalRoot normalizes WebSocket
// schemes and strips all trailing slashes.
func ValidateGHProxyURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || strings.ContainsAny(raw, "#%\\") || strings.HasSuffix(u.Host, ":") {
		return "", errors.New("GitHub proxy URL must be an HTTPS route URL (or loopback HTTP) without userinfo, query or fragment")
	}
	mount := strings.TrimSuffix(u.EscapedPath(), "/")
	if mount == "" || mount == "/" || u.RawPath != "" || u.Path != u.EscapedPath() || path.Clean(mount) != mount {
		return "", errors.New("GitHub proxy URL must include a canonical non-root mount path (for example /github)")
	}
	return validateRelayProxyURL("GitHub", "/github", raw)
}
