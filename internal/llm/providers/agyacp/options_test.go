package agyacp

import (
	"strings"
	"testing"

	"github.com/term-llm/term-llm/internal/testutil/must"
)

func neonOptions(model, effort string) []configOption {
	return []configOption{
		{ID: "model", Current: model, Options: []configChoice{{Value: "gemini-4-carbon"}, {Value: "gemini-4-neon"}}},
		{ID: "thought_level", Current: effort, Options: []configChoice{{Value: "high"}, {Value: "xhigh"}}},
	}
}

func TestConfigureUnknownBaseModel(t *testing.T) {
	const unknown = "Unknown model ID: gemini-4-neon"
	for _, tc := range []struct {
		name, model, effort, failure string
		code                         int
		wantRetry                    bool
	}{
		{"normalized subagent", "gemini-4-neon", "xhigh", unknown, -32602, true},
		{"suffixed model", "gemini-4-neon-xhigh", "", unknown, -32602, true},
		{"explicit effort overrides suffix", "gemini-4-neon-high", "xhigh", unknown, -32602, true},
		{"no effort", "gemini-4-neon", "", unknown, -32602, false},
		{"other model", "gemini-4-neon", "xhigh", "Unknown model ID: gemini-4-carbon", -32602, false},
		{"other invalid parameter", "gemini-4-neon", "xhigh", "invalid session", -32602, false},
		{"other RPC error", "gemini-4-neon", "xhigh", unknown, -32000, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := fixtureProvider(t)
			scripted(t, map[string]any{
				"session/new": []any{map[string]any{"result": map[string]any{"sessionId": "fixture-neon", "configOptions": neonOptions("gemini-4-carbon", "high")}}},
				"session/set_config_option": []any{
					map[string]any{"error": map[string]any{"code": tc.code, "message": tc.failure}},
					map[string]any{"result": map[string]any{"configOptions": neonOptions("gemini-4-neon", "xhigh")}},
				},
			})
			req := request("first")
			req.Model, req.ReasoningEffort = tc.model, tc.effort
			_, err := drain(t, p, req, "")
			log := logText(t)
			if !tc.wantRetry {
				if err == nil || !strings.Contains(err.Error(), tc.failure) || strings.Count(log, `"method":"session/set_config_option"`) != 1 || strings.Contains(log, `"method":"session/prompt"`) {
					t.Fatalf("expected original error without retry or prompt, got %v; %s", err, log)
				}
				return
			}
			must.NoErr(t, err)
			must.NoErr(t, p.configure(t.Context(), p.process, tc.model, tc.effort))
			log = logText(t)
			if strings.Count(log, `"method":"session/set_config_option"`) != 2 || !strings.Contains(log, `"value":"gemini-4-neon-xhigh"`) || strings.Contains(log, `"configId":"thought_level"`) || strings.Count(log, `"method":"session/prompt"`) != 1 {
				t.Fatalf("expected one exact-ID retry before a single prompt, got %s", log)
			}
		})
	}
}

func TestConfigureExactModelRejected(t *testing.T) {
	p := fixtureProvider(t)
	// The base is already selected, so the first call sets thought_level.
	scripted(t, map[string]any{
		"session/new": []any{map[string]any{"result": map[string]any{"sessionId": "fixture-neon", "configOptions": neonOptions("gemini-4-neon", "high")}}},
		"session/set_config_option": []any{
			map[string]any{"error": map[string]any{"code": -32602, "message": "Unknown model ID: gemini-4-neon"}},
			map[string]any{"error": map[string]any{"code": -32602, "message": "Unknown model ID: gemini-4-neon-xhigh"}},
		},
	})
	req := request("first")
	req.Model, req.ReasoningEffort = "gemini-4-neon", "xhigh"
	_, err := drain(t, p, req, "")
	log := logText(t)
	if err == nil || !strings.Contains(err.Error(), "Unknown model ID: gemini-4-neon-xhigh") || strings.Count(log, `"method":"session/set_config_option"`) != 2 || strings.Contains(log, `"method":"session/prompt"`) {
		t.Fatalf("expected exact-ID rejection without a prompt, got %v; %s", err, log)
	}
}

func TestConfigurePrefersAdvertisedExactModel(t *testing.T) {
	p := fixtureProvider(t)
	options := neonOptions("gemini-4-carbon", "high")
	options[0].Options = append(options[0].Options, configChoice{Value: "gemini-4-neon-xhigh"})
	scripted(t, map[string]any{
		"session/new": []any{map[string]any{"result": map[string]any{"sessionId": "fixture-neon", "configOptions": options}}},
	})
	req := request("first")
	req.Model, req.ReasoningEffort = "gemini-4-neon", "xhigh"
	must.NoErr(t, must.ErrOf(drain(t, p, req, "")))
	log := logText(t)
	if strings.Count(log, `"method":"session/set_config_option"`) != 1 || !strings.Contains(log, `"value":"gemini-4-neon-xhigh"`) {
		t.Fatalf("expected a single exact model selection, got %s", log)
	}
}
