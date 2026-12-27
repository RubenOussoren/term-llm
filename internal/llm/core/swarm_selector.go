package core

import (
	"errors"
	"strings"
	"unicode"
)

// SwarmSelector qualifies a conversation model for spawn preflight. An empty
// selector would silently choose each worker agent's own configured default.
func SwarmSelector(provider, model string) (string, error) {
	provider, model = strings.TrimSpace(provider), strings.TrimSpace(model)
	if provider == "" || model == "" || strings.Contains(provider, ":") ||
		strings.ContainsFunc(provider, unicode.IsSpace) || strings.ContainsFunc(model, unicode.IsSpace) {
		return "", errors.New("/swarm needs a current provider and model; select one with /model and retry")
	}
	return provider + ":" + model, nil
}
