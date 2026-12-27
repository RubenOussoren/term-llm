package agyacp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/term-llm/term-llm/internal/acp"
)

type configChoice struct {
	Value   string         `json:"value"`
	Options []configChoice `json:"options"`
}
type configOption struct {
	ID      string         `json:"id"`
	Current string         `json:"currentValue"`
	Options []configChoice `json:"options"`
}

func (proc *process) setConfigOptions(raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	var options []configOption
	if json.Unmarshal(raw, &options) != nil {
		return
	}
	if proc.options == nil {
		proc.options = map[string]configOption{}
	}
	for _, option := range options {
		proc.options[option.ID] = option
	}
}
func hasChoice(choices []configChoice, value string) bool {
	for _, choice := range choices {
		if choice.Value == value || hasChoice(choice.Options, value) {
			return true
		}
	}
	return false
}
func (p *Provider) configure(ctx context.Context, proc *process, model, effort string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	watchdog := context.AfterFunc(ctx, func() { _ = proc.stdin.Close(); _ = proc.owned.Close() })
	defer watchdog()
	base, suffix := parseEffort(model)
	if effort == "" {
		effort = suffix
	}
	if option, ok := proc.options["model"]; ok && model != "" {
		if effort != "" && hasChoice(option.Options, base+"-"+effort) {
			return p.setOption(ctx, proc, "model", base+"-"+effort)
		}
		if !hasChoice(option.Options, base) {
			return fmt.Errorf("agy ACP model %q is not advertised", model)
		}
	}
	var err error
	if base != "" {
		err = p.setOption(ctx, proc, "model", base)
	}
	if err == nil && effort != "" && effort != "default" && effort != "auto" {
		err = p.setOption(ctx, proc, "thought_level", effort)
	}
	// Some agy sessions advertise a bare model in configOptions but reject
	// it during selection. Retry only that rejection with the exact CLI ID,
	// before session/prompt and within the same configuration deadline.
	var rpc *acp.RPCError
	if base != "" && slices.Contains(effortLevels, effort) && errors.As(err, &rpc) &&
		rpc.Code == -32602 && strings.EqualFold(strings.TrimSpace(rpc.Message), "Unknown model ID: "+base) {
		return p.writeOption(ctx, proc, "model", base+"-"+effort)
	}
	return err
}

func (p *Provider) setOption(ctx context.Context, proc *process, id, value string) error {
	option, known := proc.options[id]
	if known {
		if option.Current == value {
			return nil
		}
		if !hasChoice(option.Options, value) {
			return fmt.Errorf("agy ACP option %s does not advertise %q", id, value)
		}
	}
	return p.writeOption(ctx, proc, id, value)
}

func (p *Provider) writeOption(ctx context.Context, proc *process, id, value string) error {
	var response struct {
		ConfigOptions json.RawMessage `json:"configOptions"`
	}
	if err := proc.conn.Call(ctx, "session/set_config_option", map[string]string{"sessionId": p.state.SessionID, "configId": id, "value": value}, &response); err != nil {
		return err
	}
	// agy can report an exact ID back as a base and a thought level. Let
	// the returned options take precedence over our optimistic local value.
	if option, known := proc.options[id]; known {
		option.Current = value
		proc.options[id] = option
	}
	proc.setConfigOptions(response.ConfigOptions)
	return nil
}
