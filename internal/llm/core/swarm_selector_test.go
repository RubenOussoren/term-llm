package core

import "testing"

func TestSwarmSelector(t *testing.T) {
	for _, tc := range []struct{ provider, model, want string }{
		{" team ", " sol-medium ", "team:sol-medium"},
		{"local", "llama3:8b", "local:llama3:8b"},
		{"", "model", ""}, {"provider", " ", ""},
		{"display name", "model", ""}, {"team:other", "model", ""}, {"team", "bad model", ""},
	} {
		got, err := SwarmSelector(tc.provider, tc.model)
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("SwarmSelector(%q, %q) = %q, %v; want %q", tc.provider, tc.model, got, err, tc.want)
		}
	}
}
