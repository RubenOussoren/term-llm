package proxyclient

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"

	"github.com/term-llm/term-llm/internal/fileprivacy"
)

// ValidateColabProxyToken requires a scoped proxy client token (sk-tlp-...),
// rejecting Google OAuth credentials, admin keys, and whitespace/control chars.
func ValidateColabProxyToken(token string) error {
	return validateRelayProxyToken("Colab", token, "ya29.")
}

// ValidateColabProxyURL normalizes and validates a Colab proxy route URL.
// It requires HTTPS (or HTTP only on loopback), no userinfo/query/fragment,
// and a non-root route mount path such as /colab.
func ValidateColabProxyURL(raw string) (string, error) {
	return validateRelayProxyURL("Colab", "/colab", raw)
}

// ColabStateDir returns a private per-route state directory so proxied Colab
// sessions and logs stay isolated from ~/.config/colab-cli.
func ColabStateDir(root string) (string, error) {
	canonical, err := ValidateColabProxyURL(root)
	if err != nil {
		return "", err
	}
	configDir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(canonical))
	dir := filepath.Join(configDir, "term-llm", "proxy-colab", hex.EncodeToString(sum[:8]))
	if err := fileprivacy.MkdirAll(dir); err != nil {
		return "", err
	}
	return dir, nil
}
