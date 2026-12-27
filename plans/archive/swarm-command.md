# `/swarm` v0: a one-turn prompt for code mode
Status: implemented

Implementation notes: the launch instruction is projected onto a private provider request, not stored in the run history. The run remembers the invocation across retries and steering. If compaction drops the task before launch, the command asks for a resend rather than launching on a summary. Reload during launch fails explicitly rather than checkpointing the opt-in. The command catalog and Responses wire helpers moved into their existing smaller packages to stay within the size limits. The examples below describe intended model behavior, not live roster benchmarks.

**The host supplies the instructions. The model builds the swarm.** On an explicit `/swarm` send, inject the live `swarm.help()` overview followed by a short set of defaults. The current assistant writes the `spawn_script` cell, runs the workers and synthesizes the answer. No preliminary help call, natural-language parser or host-generated JavaScript.

## User experience

| Input | Expected behavior |
|---|---|
| `/swarm review this diff` | 10 workers on the current model, with complementary scopes. The coordinator is extra. |
| `/swarm use 20 neon workers to review the frontend` | 20 Neon workers. The coordinator stays on the current model. |
| `/swarm review the last 20 commits` | 10 workers. The 20 describes the work. |
| `/swarm have 3 opus and 2 sol independently diagnose this failure` | Five independent diagnoses, then compare the evidence. |
| `/swarm use one worker per provider to update the docs` | Discover providers first. Assign disjoint edits or have the parent edit shared files. |
| `/swarm use 6 workers to propose designs, then 2 to critique them` | Two waves. Pass the proposals to the critics; boards are private to each run. |

For the Neon example, the coordinator might say *“I’ll split the frontend into 20 review areas and assign one Neon worker to each.”* Show existing script and child activity. End with one answer, e.g. *“19 of 20 reviews completed. I verified three regressions; offline sync is still unreviewed.”* No new confirmation dialog or progress UI. Normal permissions and approvals still apply.

Bare `/swarm` shows local help without sending anything:

```text
/swarm <task> — 10 workers on your current model by default. Each worker uses tokens.
/swarm review this diff
/swarm use 20 neon workers to review the frontend
```

## Exact injected prompt

Send one request-only developer message immediately before the original user invocation. The reference comes first because its example uses two workers and omits `model`; the command defaults below override that example. The task stays in the user message, never interpolated by the host into developer instructions or JavaScript.

```text
{{swarm_help_overview}}

/swarm — for the following user request only
The reference above is the result of swarm.help(). Do not fetch it again.
You are the coordinator. Design the roster for the user's task and write a
spawn_script cell that calls swarm.run(). Do not loop over spawn_agent.

Unless the user says otherwise:
- Use 10 workers, excluding yourself, in one wave.
- Set the run's model explicitly to {{current_selector}}.
- Leave concurrency to the host.

Honor requested counts, model mixes, roles and stages. Count workers, not
inputs: “20 Neon workers” means 20 workers; “20 commits” does not.
Use known provider:model selectors. If a requested model is unclear or
unavailable, or a roster exceeds the limit, ask rather than substituting
models or silently reducing the count.

Inspect what you need, then briefly announce the roster and approach.
Give suitable agents self-contained assignments. Split work by scope or
perspective unless independent attempts are more useful. For edits, assign
disjoint ownership and integrate shared changes yourself.

Follow the receipt and recovery instructions above. Continue existing work
on tool results or steering; don't launch it again. Verify important findings,
test changes and give one answer, including failures and coverage gaps.
```

These are **model instructions, not hard guarantees** about the roster. The existing runtime enforces permissions, model validation, concurrency, roster limits and cancellation. A host with eight slots can schedule 20 workers; it cannot promise 20 simultaneous workers. The current roster limit is 128 per run.

## How it works

### Share one live reference

Move only the default topic from `internal/codemode/swarm_help.js` to embedded Markdown in `internal/codemode`. A platform-independent `codemode.SwarmHelp(limit int) string` renders the host limit. In `wasm.go`, `machine.setup` passes the JSON-encoded result to the JS help factory instead of the integer. Leave the optional `tools` and `examples` topics and unknown-topic errors alone.

Use the same renderer for `{{swarm_help_overview}}` with the eligible native tool's `SwarmLimit(ctx)`. No QuickJS startup or extra model turn to fetch help. Keep tool definitions identical for ordinary and `/swarm` requests with the same capabilities, so opting in doesn't invalidate the cached tool prefix. Reword the existing `spawn_script` hint once for everyone:

> Run `return swarm.help()` first unless its output is already provided.

### Admit one deliberate send

Both composers recognize the exact leading token, case-insensitively, followed by whitespace or end of input. The built-in wins over a same-named skill. Completion, `/swa`, `/swarmish`, inline prose, attachments and history never activate it. Unlike `/persistent`, send the **whole invocation**, preserving multiline text, quotes and attachments. When busy, keep the draft and explain that `/swarm` needs a new turn. Never queue it or submit it as steering.

- **Terminal:** register in `internal/tui/chat/commands.go` and check the typed name even after prefix resolution. Guard the separate streaming path in `handlers_composer.go`. Share the busy check from `cmdPersistent` in `commands_model.go` for streaming, branch work, pending model switches, reload continuation and steering handoff. Carry intent through `sendUserTurn` and `startStreamTurn` in `streaming.go`, both direct to the engine and via `internal/run.Request` → `internal/app/serve/runner.go`.
- **Web:** add completion in `frontend/src/domain/completions.ts` and handle the command before skill fallback in `frontend/src/components/Composer.tsx`. Pass `swarm: true` via send options and `frontend/src/stores/run-engine.ts` to the existing Responses request. Declare the optional field in `internal/app/serve/serve_protocol_responses.go`. Accept it only on a fresh first-party user turn. The bit is the opt-in; don't parse the text again on the server. It grants no capabilities. Never accept client-supplied developer instructions through this field.

### Resolve the default and check availability

Capture the selected provider **key** and model after model selection. Carry the qualified selector in memory only, e.g. `core.Request.SwarmModel` with `json:"-"` and empty meaning off. Quote it as data for `{{current_selector}}`. Preserve supported effort suffixes already present. Don't invent one or use a display name. If the selector can't be determined, report that instead of falling back to agent defaults.

A run-level `model` is essential: omission uses each agent's configured default. Per-assignment overrides win. The coordinator resolves names like “neon” from known selectors or user instructions, not a new alias table. `internal/tools/swarm_preflight.go` validates the roster before any member starts.

On the **first provider turn**, after tool selection and before `provider.Stream` in `internal/llm/engine/turn_open.go`, check availability once for command admission. Factor the checks in `Engine.addSwarmHint` into a helper returning the limit or a reason: code mode unavailable, missing or filtered native lifecycle tools, or no swarm capacity. If ineligible, stop before inference. Keep the already-admitted user message visible and explain how to retry, e.g. *“/swarm needs wait_agent. Enable it and resend the command. No workers started.”* Do not wait for a later eligible turn or fall back to solo work.

Later tool turns still use normal runtime permission checks and eligibility-based hints. A restricted tool choice must not rerun command admission or prevent the coordinator from reporting work already done.

### Anchor the instruction to the invocation

Insert `core.RequestOnlyText(core.RoleDeveloper, …)` **once** into the root run's private message sequence immediately before the originating user message, before provider projection. Preserve that pair as tool results and steering append. A retry reuses the same pair. Do not repeatedly call `core.WithTurnContext` on the latest user message: steering could move the launch instruction after the first swarm had started.

Keep this out of the persisted `SentTurnContext` log and native `ProviderConversation.TurnContext` repeat list. Those are designed to replay context; this is a one-off instruction. Full-history providers see the original pair; native sessions receive it with the original unsent input, not again with each steering message. Keep `ProviderConversation.Messages` and the durable transcript free of the injected text. If compaction removes the original pair, don't reattach the launch prompt to a later message.

Never inherit the opt-in in workers, automatic goal follow-ups, restored history or the next normal turn. After “implement the second suggestion,” the assistant should not launch another swarm merely because the previous request did.

## Example cell the model might write

For the Neon example, assume the coordinator has identified 20 distinct `areas`, resolved `selector` and confirmed `codebase` is available. This illustrates the model's job, not a script template shipped by the host.

```js
return await swarm.run({
  label: 'Frontend review',
  model: selector,
  agents: areas.map(area => ({
    agent: 'codebase',
    prompt: `Review ${area} for regressions. Do not edit. Return evidence with file:line and impact.`,
  })),
});
```

The injected reference already explains `wait_script` on yield, `partial` and `failed` receipts, and `wait_agent` with the native `agent_id` for `result_pending`. Keep these details in that one source.

## Implementation and acceptance checks

**Step 0 — package size.** Recheck `make complexity` before implementation. At review time `internal/tui/chat` was three lines over its allowance and `internal/app/serve` one over. If still needed, move command completion types and `filterCommandEntries` from `commands.go` to the existing `chat/composer` package, and the two effort normalization helpers from `serve_protocol_responses.go` to `serve/wire`. Preserve behavior with focused tests. Keep the adapters small and don't raise baselines.

1. **Help parity:** extend `TestSwarmHelpAndExample` to compare the JS overview byte-for-byte with the Go renderer and execute the fenced example. Check another host limit in engine tests. Verify identical eligible tool specs before, during and after `/swarm`, with no automatic help cell.
2. **Command routing:** test exact names, bare help, prefixes, collisions, quoted multiline input, attachments, busy states and both TUI send paths. On web, test fresh-turn admission, refusal of continuation requests and no server-side inference from slash text alone.
3. **Provider behavior:** record ordinary and native requests. Check a switched model, a custom provider key and a different worker default. Steer after launch and verify no moved or duplicated instruction. Test retry, compaction, cancellation, reload and a normal follow-up. Missing capabilities must produce a specific error with zero provider calls and no workers.
4. **Execution:** use `internal/llm/engine/codemode_swarm_test.go` and `internal/app/serve/swarm_codemode_test.go` fixtures for model precedence, queueing, partial receipts and yield without relaunch. Evaluate the example prompts separately; a scripted mock can't prove natural-language interpretation. Review proposed rosters before running large paid tests.
5. **Release:** document usage and cost in `docs-site/content/guides/usage.md`. Run focused isolated Go and frontend tests, the frontend build, `make check-changed` and `make complexity`.

Out of scope: a new scheduler, CLI flags, configuration keys, persistent swarm mode, bundled skill, dedicated progress UI or changes to `term-llm swarm`.
