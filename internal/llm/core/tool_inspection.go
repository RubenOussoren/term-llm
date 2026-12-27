package core

// ToolCatalogueInspector reads authorized cached tools without preparing a turn.
type ToolCatalogueInspector interface {
	InspectCatalogue(sessionID string) ToolCatalogue
}

// ToolCatalogue captures one session's planner evidence and cached definitions.
type ToolCatalogue struct {
	Basis        string
	Diagnostics  *ToolDiscoveryDiagnostics
	Servers      []CatalogueServer
	Entries      []CatalogueEntry
	Search       *ToolSpec
	NativeSearch bool
}

type CatalogueServer struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

type CatalogueEntry struct {
	Spec                                       ToolSpec
	Server, OriginalName, Namespace, ChildName string
	State, Delivery, Reason                    string
	EstimatedTokens                            int
	OutputSchema                               map[string]any
	Annotations                                any
}
