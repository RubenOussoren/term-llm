package chat

import (
	"strings"

	tea "charm.land/bubbletea/v2"
)

const swarmCommandName = "swarm"

func isSwarmInvocation(input string) bool {
	for token := range strings.FieldsSeq(input) {
		return strings.ToLower(token) == "/"+swarmCommandName
	}
	return false
}

func (m *Model) cmdSwarm(input string) (tea.Model, tea.Cmd) {
	// A unique prefix can resolve here, but only the exact token opts in.
	if !isSwarmInvocation(input) {
		return m.showFooterWarning("Type /swarm <task> to start a swarm.")
	}
	if rawCommandArgs(input) == "" {
		return m.showSystemMessage("`/swarm <task>` — 10 workers on your current model by default. Each worker uses tokens.  \n/swarm review this diff  \n/swarm use 20 neon workers to review the frontend")
	}
	if m.foregroundTurnBusy() {
		return m.showFooterWarning("/swarm needs a new turn. Wait for the current work to finish.")
	}
	return m.sendSwarmTurn(input)
}
