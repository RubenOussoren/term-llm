package inspect

import "github.com/term-llm/term-llm/internal/llm/core"

// Definitions is the read-only definition browser snapshot. Bodies are not
// included in the index; only references to the corresponding formats are.
type Definitions struct {
	SnapshotID   string                 `json:"snapshot_id"`
	Basis        string                 `json:"basis"`
	Servers      []core.CatalogueServer `json:"servers,omitempty"`
	Rows         []Definition           `json:"rows"`
	NativeSearch bool                   `json:"native_search,omitempty"`
	Details      []StatRow              `json:"details,omitempty"`
	bodies       map[string]Body
}

type Definition struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Source          string `json:"source"`
	Server          string `json:"server,omitempty"`
	OriginalName    string `json:"original_name,omitempty"`
	Namespace       string `json:"namespace,omitempty"`
	ChildName       string `json:"child_name,omitempty"`
	Description     string `json:"description,omitempty"`
	State           string `json:"state,omitempty"`
	Delivery        string `json:"delivery,omitempty"`
	Reason          string `json:"reason,omitempty"`
	EstimatedTokens int    `json:"estimated_tokens,omitempty"`
	SchemaBytes     int    `json:"schema_bytes,omitempty"`
	BlockID         string `json:"block_id,omitempty"`
	CatalogueID     string `json:"catalogue_id,omitempty"`
}

// StateLabel describes the planner's selection, not the provider's request.
func StateLabel(state string) string {
	switch state {
	case "pinned":
		return "Pinned"
	case "active":
		return "Active"
	case "deferred":
		return "Deferred"
	case "client_deferred":
		return "Client-deferred"
	case "pending_reload":
		return "Pending reload"
	case "":
		return "Local"
	default:
		return "Unknown"
	}
}

func DeliveryLabel(delivery string) string {
	switch delivery {
	case "direct":
		return "Direct schema"
	case "discovery":
		return "Via discovery"
	case "catalogue":
		return "Catalogue only"
	case "client":
		return "Client decides what is loaded; model visibility unknown"
	case "":
		return "Runtime definition"
	default:
		return "Unknown"
	}
}

func BasisLabel(basis string) string {
	switch basis {
	case "last_plan":
		return "MCP discovery: last plan"
	case "no_plan":
		return "Discovery resolves on the first request."
	case "stale":
		return "Catalogue changed since the last plan."
	default:
		return "Current runtime"
	}
}
