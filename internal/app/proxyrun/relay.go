package proxyrun

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/term-llm/term-llm/internal/config"
	"github.com/term-llm/term-llm/internal/fileprivacy"
	"github.com/term-llm/term-llm/internal/pathutil"
)

type relaySpec struct {
	label        string
	loginHint    string
	envURL       string
	envTokenFile string
	envToken     string
	validateURL  func(string) (string, error)
	validateTok  func(string) error
}

func (s relaySpec) resolve(rawURL, rawToken, rawTokenFile string, env []string) (root, token, tokenFile string, err error) {
	urlVal := strings.TrimSpace(rawURL)
	if urlVal == "" {
		urlVal = strings.TrimSpace(lookupEnv(env, s.envURL))
	}
	if urlVal == "" {
		return "", "", "", fmt.Errorf("%s proxy run requires --url or %s; %s", s.label, s.envURL, s.loginHint)
	}
	resolvedURL, err := config.ResolveProxySRV(urlVal)
	if err != nil {
		return "", "", "", fmt.Errorf("resolve %s proxy URL: %w", s.label, err)
	}
	root, err = s.validateURL(resolvedURL)
	if err != nil {
		return "", "", "", err
	}
	token, tokenFile, err = s.resolveToken(rawToken, rawTokenFile, env)
	if err != nil {
		return "", "", "", err
	}
	if err := s.validateTok(token); err != nil {
		return "", "", "", err
	}
	return root, token, tokenFile, nil
}

func (s relaySpec) resolveToken(rawToken, rawTokenFile string, env []string) (string, string, error) {
	tokenFile := strings.TrimSpace(rawTokenFile)
	rawTok := strings.TrimSpace(rawToken)
	if tokenFile != "" && rawTok != "" {
		return "", "", errors.New("pass either --token-file or --token, not both")
	}
	if tokenFile == "" && rawTok == "" {
		tokenFile = strings.TrimSpace(lookupEnv(env, s.envTokenFile))
	}
	if tokenFile != "" {
		tok, err := readPrivateTokenFile(s.label, tokenFile)
		if err != nil {
			return "", "", err
		}
		return tok, tokenFile, nil
	}
	if rawTok != "" {
		resolved, err := config.Cred(rawTok).Resolve()
		if err != nil || strings.TrimSpace(resolved) == "" {
			return "", "", fmt.Errorf("%s proxy token could not be resolved; check --token reference", s.label)
		}
		refFile := ""
		if strings.HasPrefix(rawTok, "file://") {
			// Resolution already validated this URL. Strip aliases of the decoded
			// token file path from the child environment as for --token-file.
			refFile, _, _ = pathutil.ParseLocalFileURL(rawTok)
		}
		return strings.TrimSpace(resolved), strings.TrimSpace(refFile), nil
	}
	if envTok := strings.TrimSpace(lookupEnv(env, s.envToken)); envTok != "" {
		return envTok, "", nil
	}
	return "", "", fmt.Errorf("%s proxy run requires --token-file, %s, %s, or --token; %s", s.label, s.envTokenFile, s.envToken, s.loginHint)
}

func readPrivateTokenFile(label, path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("cannot open %s proxy token file", label)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || fileprivacy.CheckFile(st) != nil || st.Size() > 16<<10 {
		return "", fmt.Errorf("%s proxy token file must be a private regular file (0600, <= 16 KiB)", label)
	}
	data, err := io.ReadAll(io.LimitReader(f, (16<<10)+1))
	if err != nil || len(data) > 16<<10 {
		return "", fmt.Errorf("cannot read %s proxy token file", label)
	}
	tok := strings.TrimSpace(string(data))
	if tok == "" {
		return "", fmt.Errorf("%s proxy token file is empty", label)
	}
	return tok, nil
}

func lookupEnv(env []string, key string) string {
	if env == nil {
		return os.Getenv(key)
	}
	for i := len(env) - 1; i >= 0; i-- {
		if value, ok := strings.CutPrefix(env[i], key+"="); ok {
			return value
		}
	}
	return ""
}
