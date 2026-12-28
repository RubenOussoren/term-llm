package cmd

import (
	"reflect"
	"testing"
)

func TestConfigValueCompletionProviderPaths(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	for _, tc := range []struct {
		key, prefix string
		want        []string
	}{
		{key: "providers.anthropic.credentials", want: []string{"api_key", "claude"}},
		{key: "providers.openai.credentials", want: []string{"api_key"}},
		{key: "providers.anthropic.credentials", prefix: "x", want: nil},
		{key: "providers.anthropic.nested.credentials", want: nil},
		{key: "providers.anthropic.nested.model", want: nil},
		{key: "providers.anthropic.nested.fast_model", want: nil},
		{key: "providers.anthropic.nested.reasoning", want: []string{"auto", "enabled", "disabled"}},
		{key: "providers.anthropic.nested.fast_provider", prefix: "anthropi", want: []string{"anthropic"}},
		{key: "providers.fast_provider", prefix: "anthropi", want: []string{"anthropic"}},
	} {
		t.Run(tc.key+"/"+tc.prefix, func(t *testing.T) {
			got := configValueCompletions(tc.key, tc.prefix)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("configValueCompletions(%q, %q) = %#v, want %#v", tc.key, tc.prefix, got, tc.want)
			}
		})
	}
}
