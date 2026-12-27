# Inspect tool definitions and MCP discovery in Web and chat TUI
Status: implemented

`Planner.InspectCatalogue` supplies cached, authorized rows to `inspect.BuildDefinitions`. Both `InspectTools` in Web and `toolBrowser` in chat consume that index. The chat history footer offers Enter for the first visible call with a unique runtime name; `m` and `f` cycle filters rather than opening menus. Local tools without explicit provenance are labelled Local, not guessed to be built-ins or skills. Status-only servers are omitted under an explicit allowlist unless at least one authorized row establishes visibility. The two JSON formats are normalized views, not captures of historical requests.

## The user question

“I can see a call to `search_issues`. Which server owns it, what arguments does it accept, and why can't I find it in the tool list?” Answer that without making a model request, connecting to a server, or loading the tool into the session.

Keep **Conversation** and **Tool definitions** one action apart. A call is historical evidence. A definition is a read-only runtime snapshot, not evidence of what a model received on that turn. Never label the catalogue “in context” or “sent to model”.

## What opens

- Keep Conversation as the default and preserve its scroll position, expansion and filters. Rename the web history filter **Tool calls & results**. Put **Tool definitions · N** beside Conversation, outside the transcript scroller, even when no definitions are available. N counts distinct authorized rows, not calls. Use `—` for unavailable, `0` for a confirmed empty set.
- From a call, **View current definition** opens the matching entry even if hidden by filters. Back restores the call and prior filters. Never silently match a different server or imply that a current schema was used historically. If unresolved, retain the call and explain that no current match exists.
- In chat TUI, keep the existing title and a persistent `t:tools` hint with the count. Replace the long inline definitions dump with a summary and jump. `t` returns to history; **keep `d` for half-page down**. Preserve the existing system prompt, model, discovery and conversation information.

## Definition browser

Example, not a fixed layout. Counts are derived from rows. The example is a portable, deferred plan.

```text
Conversation    [Tool definitions · 15]                  Refresh
Current runtime · MCP discovery: last plan · deferred / portable
MCP: 3 servers · 1 pinned · 2 active · 4 deferred   Details
[All sources ▾] [All states ▾] [Filter by server or tool…]  15 of 15

MCP / github              github__search_issues
 > search_issues  Active  github / search_issues · Active · Direct schema
   get_issue      Pinned  Loaded by tool search
   create_issue   Deferred
MCP / linear              Search issues and pull requests across repositories.
   get_issue      Active
   search_issues  Deferred [Parameters] [Definition JSON] [MCP catalogue]
MCP / docs                 query   string   required   Search expression
   …                       limit   integer  optional   Maximum results
Local tools · 8
```

- Group by MCP server and local tools. Distinguish known built-ins, skills and discovery helpers when provenance exists; don't guess from name syntax. Sort deterministically within groups. Search server, original name, flat name and namespace/child. Combine text, source (all, local, MCP, individual server) and state filters. Show matching/total separately from unfiltered discovery totals. A no-match state offers **Clear filters**.
- Show the full description, flat runtime name, server/original identity, native namespace/child when different, state, delivery path and known reason. An active row might say “Loaded by tool search”; a deferred row says “Catalogue only. Inspecting this tool won't activate it.” Never invent a turn, eviction, or reason. Show a reason category, not raw queries or arguments.
- **Parameters** puts required fields first and shows type, descriptions, defaults, enum and constraints when known. Preserve nested structures; where a summary would misrepresent a union, reference or other schema, link to the complete JSON. Missing/invalid schema is not “no parameters”.
- **Definition JSON** is term-llm's normalized `{name, description, schema}`. **MCP catalogue** shows available original identity, normalized input/output schemas and safe annotations. Neither is a wire capture. Web Copy names the selected format and copies only a complete body. Treat server-provided strings as untrusted plain text; neutralize terminal control sequences.
- **Details** expands configured → resolved mode (`auto` → `eager` or `deferred`), strategy (`portable` or `native` when applicable), fallback reason, working set/limit, per-server counts and recent activation/eviction diagnostics. Show estimated schema tokens by state where supported, never as actual usage or guaranteed savings. Omit unknown values.
- Keep authorized server groups visible even with no tools: starting, needs authentication, failed, ready/empty, or refresh failed with cached data, when known. Use sanitized status text, not raw errors, credentials, URLs or configuration. Don't reveal hidden servers or denied tool identities/counts.

## Interaction parity

Web uses the current Inspect modal, tokens and toolbar. Desktop: independently scrollable list and detail. Narrow screens: list → detail → Back, not a horizontally scrolling server list. Provide keyboard navigation, visible focus, selected state and text labels, not color alone. Refresh preserves selection by identity if present; if it disappeared, show that explicitly. Never reuse another session's selection or cached body.

TUI tools mode: `j/k` select, arrows and paging scroll details, `/` searches, `m` chooses source, `f` chooses state, `s` toggles definition JSON, `r` toggles MCP catalogue where available, `R` rereads the snapshot. Enter opens narrow detail. Esc closes the innermost search/menu/detail before returning to history; `q` closes the inspector outside text entry. Show only applicable key hints. Preserve existing history keys. Use the same stacked layout on narrow terminals and preserve selection on resize.

## What the status means

Separate **planner state** from **delivery path**. The latter describes how the plan makes a tool available, not a recorded request. Only assign it with supporting planner evidence.

| Evidence | Display |
|---|---|
| Local registry only | Local · runtime definition; no MCP state |
| Eager or pinned direct definition | Pinned or active as reported · Direct schema |
| Portable deferred strategy, activated | Active · Direct schema |
| Native deferred strategy, activated through discovery | Active · Via discovery (not necessarily a top-level function) |
| Authorized, not selected by the local planner | Deferred · Catalogue only |
| Client handles deferred loading | Client-deferred · Client decides what is loaded; model visibility unknown |
| Missing or mismatched planner evidence | Unknown · explain why; do not infer deferred from absence |

Client-deferred is distinct from catalogue-only, even if aggregate diagnostics bucket both as deferred. Show pending reload separately where known. Count a tool once. Represent portable `tool_search` when the plan supplies it, and native search as a capability, not a fabricated function schema. Do not assume every registered tool survives per-request filtering or code mode.

## Snapshot contract

1. **Fix the missing source.** Today `internal/app/serve/serve_inspect.go` merges registry specs with active MCP specs; `internal/tui/chat/commands_skills.go` supplies its own inputs. Neither active specs nor aggregate diagnostics can reconstruct the deferred rows. Add a read-only session projection in `internal/tooldiscovery` over the already cached, authorized catalogue and planner state. Preserve explicit server/original/flat/namespace identity, schema hash, pinned/active/delegated flags and sanitized reasons. Never split `__`, infer individual states from counts, or deduplicate by child name.
2. **Consistent evidence.** Capture immutable planner data at one revision and validate catalogue generation/hash and session scope. Avoid calling plugins or doing I/O under runtime/planner locks. Derive totals from the same authorized rows after policy and approval filtering. If evidence doesn't line up, label it stale rather than merging old totals with new rows. Don't run discovery, create a runtime, reconnect, call `tools/list`, refresh an MCP cache, or mutate activation, recency, eviction or token budgets. Refresh means reread only.
3. **Shared rendering data.** `internal/inspect` owns one projection consumed by both frontends. Add optional, typed fields to the v1 inspect contract: snapshot identity/basis, server summaries, row identity/source, state, delivery, reason category, schema availability/bytes, estimates and opaque body references. Keep legacy runtime tools and diagnostics compatible; don't overload the active-only list with deferred entries for old clients. Fall back to the existing runtime definitions without unsupported state labels on older servers.
4. **Correct lazy bodies.** Keep schemas out of the initial listing. The current `runtime.tool.N` is positional and the body request rebuilds the document. Bind new references to session, snapshot, tool identity, format and definition content, independent of ordering and transcript revision. Validate authorization again on each read. On mismatch return unavailable/stale and offer refresh, never another tool's schema. Retain bounded ID grammar, batch and byte limits. Discard late responses after selection, session or snapshot changes. Render an unavailable or oversized body as such; keep the row and other tools usable.

## Empty and partial states

- **Runtime busy / not loaded:** keep history available, explain the condition and offer reread. Opening persisted history must not start a runtime. No planner: list available local definitions without discovery badges.
- **No plan yet:** show authorized cached definitions with unknown selection and “Discovery resolves on the first request.” **Catalogue changed:** mark old evidence stale; never apply a previous definition's state to a new schema.
- **Live versus last plan:** label the basis explicitly. Recent events are historical, not current membership. Never substitute global or parent-session state for a child session.

## Delivery and acceptance

1. Ship the shared projection and snapshot-safe bodies behind the existing inspect surface, then wire both clients. Test a common fixture of eight local tools and seven MCP tools across three servers: one pinned, two active, four deferred. Both clients show 15 definitions; filtering deferred yields four, with identical identities, reasons and counts. Two servers may both expose `search_issues`, including a sanitized or collision-suffixed flat name.
2. Exercise portable, native, eager and delegated paths; pre-turn, stale catalogue, pending reload, failed server, unloaded and busy runtime, disabled discovery, policy denial, malformed schema, and a current call with no matching definition. Verify no MCP requests, runtime creation or planner changes on open, search, body fetch, copy or refresh.
3. Reorder tools between list and body, replace a schema under the same name, revoke access, change sessions and race two detail requests. No wrong or unauthorized body may appear. With 500+ tools, list payload contains no schema bodies and selection fetches only the requested format.
4. Exercise web focus/back, mobile navigation, TUI resize, `d` scrolling, `t` switching, search cancellation and history restoration. Check old-server fallback and existing conversation inspection. Run targeted Go, frontend and browser checks, API type checks, plans lint and complexity before rollout.

Not in this proposal: per-request recording or replay, raw MCP wire capture, changing discovery policy, pinning/activating/executing tools, server management, or adding a new runtime to ask mode. A future **Sent on turn N** view requires request-specific evidence and a separate retention/privacy decision.
