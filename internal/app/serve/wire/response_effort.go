package wire

import (
	"strings"

	"github.com/term-llm/term-llm/internal/llm"
)

// NormalizeReasoningEffort trims whitespace and folds the literal "default"
// value (sent by older clients and stale localStorage entries) to an empty
// string so that providers receive "" meaning "use the provider default"
// rather than a bogus "default" value that would produce an upstream 400.
func NormalizeReasoningEffort(value string) string {
	v := strings.TrimSpace(value)
	if strings.EqualFold(v, "default") {
		return ""
	}
	return v
}

// NormalizeProviderModelEffort canonicalizes the web/API split between model
// identity and reasoning effort. Older URLs, localStorage values, and CLI-style
// model names may encode effort as a model suffix (for example
// "gpt-5.5-medium"). The web UI has a separate effort selector, so the server
// must not echo a suffixed model and a separate reasoning_effort at the same
// time. Provider-aware parsing avoids false positives such as
// "gpt-5.1-codex-max", where "max" is part of the model name for GPT-5
// providers rather than a supported effort level.
//
// Precedence: an explicit reasoning_effort wins over a suffix. If no explicit
// effort is present, a supported suffix is promoted into reasoning_effort.
func NormalizeProviderModelEffort(provider, model, effort string) (string, string) {
	model = strings.TrimSpace(model)
	effort = NormalizeReasoningEffort(effort)
	if model == "" {
		return "", effort
	}

	base, suffixEffort := llm.BaseModelAndEffortForProvider(provider, model)
	if base == "" {
		return model, effort
	}
	if suffixEffort == "" {
		return base, effort
	}
	if effort == "" {
		effort = suffixEffort
	}
	return base, effort
}
