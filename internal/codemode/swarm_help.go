package codemode

import (
	_ "embed"
	"strconv"
	"strings"
)

//go:embed swarm_help.md
var swarmHelpOverview string

// SwarmHelp renders the default swarm.help() topic with the host's concurrency limit.
func SwarmHelp(limit int) string {
	return strings.ReplaceAll(swarmHelpOverview, "{{host_limit}}", strconv.Itoa(limit))
}
