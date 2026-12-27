package wire

import (
	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/session"
)

const swarmReceiptRecord = "web-swarm-receipts"

// SwarmInstructionReceipts loads display metadata once per transcript page.
// Only stable user submission IDs are recorded, never the prompt or selector.
func SwarmInstructionReceipts(store session.Store, sessionID string) map[string]bool {
	var receipts map[string]bool
	records := core.SessionRecords{Store: session.EngineRecords(store)}
	records.Load(sessionID, swarmReceiptRecord, &receipts)
	return receipts
}

// RecordSwarmInstructions runs under the session's active response ownership.
// The user row has already committed; keep the receipt separate so we don't
// rewrite the transcript or introduce provider-visible parts after admission.
func RecordSwarmInstructions(store session.Store, sessionID, clientID string) {
	records := core.SessionRecords{Store: session.EngineRecords(store)}
	var receipts map[string]bool
	if _, err := records.Read(sessionID, swarmReceiptRecord, &receipts); err != nil || receipts[clientID] {
		return
	}
	if receipts == nil {
		receipts = make(map[string]bool)
	}
	receipts[clientID] = true
	records.Save(sessionID, swarmReceiptRecord, receipts)
}
