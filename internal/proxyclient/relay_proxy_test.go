package proxyclient

import (
	"strings"
	"testing"

	"github.com/term-llm/term-llm/internal/testutil/must"
)

func TestValidateGHProxyURL(t *testing.T) {
	good := []struct {
		in, want string
	}{
		{"https://proxy.example.com/github", "https://proxy.example.com/github"},
		{"https://proxy.example.com/github/", "https://proxy.example.com/github"},
		{"https://Proxy.Example.COM:443/team/github/", "https://proxy.example.com/team/github"},
		{"http://127.0.0.1:8082/github", "http://127.0.0.1:8082/github"},
		{"http://127.0.0.1:80/github/", "http://127.0.0.1/github"},
		{"http://localhost:8082/github/", "http://localhost:8082/github"},
		{"http://[::1]:8082/github", "http://[::1]:8082/github"},
	}
	for _, tc := range good {
		got, err := ValidateGHProxyURL(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("ValidateGHProxyURL(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}

	bad := []string{
		"",
		"   ",
		"http://proxy.example.com/github",
		"http://0.0.0.0:8082/github",
		"https://proxy.example.com",
		"https://proxy.example.com/",
		"https://proxy.example.com//",
		"ws://127.0.0.1:8082/github",
		"wss://proxy.example.com/github",
		"ftp://proxy.example.com/github",
		"https://user:pass@proxy.example.com/github",
		"https://proxy.example.com/github?a=1",
		"https://proxy.example.com/github?",
		"https://proxy.example.com/github#frag",
		"https://proxy.example.com/github#",
		"https://proxy.example.com/github/..",
		"https://proxy.example.com/github/../other",
		"https://proxy.example.com/./github",
		"https://proxy.example.com/github/.",
		"https://proxy.example.com/github//sub",
		"https://proxy.example.com//github",
		"https://proxy.example.com/github//",
		"https://proxy.example.com/github/%2e%2e",
		"https://proxy.example.com/github/%2fsub",
		"https://proxy.example.com/github/%5csub",
		"https://proxy.example.com/github\\sub",
		"https://proxy.example.com/%67ithub",
		"https://proxy.example.com:/github",
		"https://proxy.example.com/gh bad",
		"https://proxy.example.com/gh\x00",
	}
	for _, raw := range bad {
		if got, err := ValidateGHProxyURL(raw); err == nil {
			t.Errorf("ValidateGHProxyURL(%q) unexpectedly accepted as %q", raw, got)
		}
	}
}

func TestValidateGHProxyToken(t *testing.T) {
	good := "sk-tlp-" + strings.Repeat("a", 64)
	must.NoErr(t, ValidateGHProxyToken(good))

	bad := []string{
		"",
		"sk-tlp-",
		"ghp_1234567890abcdef",
		"github_pat_1234567890abcdef",
		"gho_1234567890abcdef",
		"ghu_1234567890abcdef",
		"ghs_1234567890abcdef",
		"ghr_1234567890abcdef",
		"sk-tlpadm-123456",
		"admin_secret",
		"ya29.google",
		good + " extra",
		good + "\n",
		"sk-tlp-has:colon",
		"sk-tlp-nonascii-\u00e9",
		"sk-tlp-" + strings.Repeat("a", 20<<10),
	}
	for _, tok := range bad {
		if err := ValidateGHProxyToken(tok); err == nil {
			t.Errorf("ValidateGHProxyToken(%q) unexpectedly accepted", tok)
		}
	}
}
