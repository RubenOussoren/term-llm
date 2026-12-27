package composer

import (
	"reflect"
	"testing"
)

func TestFilterCommandEntries(t *testing.T) {
	catalog := []Command{
		{Name: "share"},
		{Name: "shell", Aliases: []string{"sh"}},
		{Name: "swarm", Usage: "/swarm <task>"},
		{Name: "review-diff", Kind: SlashEntrySkill, ArgumentHint: "[path]", Source: "local"},
		{Name: "mcp", Aliases: []string{"servers"}, Subcommands: []Subcommand{
			{Name: "start", Description: "Start a server"},
			{Name: "stop", Description: "Stop a server"},
		}},
	}
	// The catalog order, exact match precedence, alias handling, and metadata
	// are consumed by both the completion popup and the dynamic skill picker.
	for _, tt := range []struct {
		query string
		want  []Command
	}{
		{"", catalog},
		{"/SH", catalog[:2]},
		{"/SHELL", catalog[1:2]},
		{"/swa", catalog[2:3]},
		{"/swarm task", nil},
		{"/rdiff", catalog[3:4]},
		{"/SERVERS STO", []Command{{Name: "mcp stop", Description: "Stop a server"}}},
		{"/unknown start", nil},
	} {
		t.Run(tt.query, func(t *testing.T) {
			if got := FilterCommandEntries(catalog, tt.query); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("FilterCommandEntries(%q) = %#v, want %#v", tt.query, got, tt.want)
			}
		})
	}
}
