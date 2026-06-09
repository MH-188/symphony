# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What Symphony is

Symphony is an autonomous work orchestrator: it polls an issue tracker (Linear), creates an
isolated per-issue workspace, launches Codex in [app-server mode](https://developers.openai.com/codex/app-server/)
inside that workspace, and drives the issue to completion across multiple turns without human
supervision. The repo root holds the language-agnostic [`SPEC.md`](SPEC.md) (the contract). The
working code lives in `elixir/`, an Elixir/OTP reference implementation of that spec.

`elixir/WORKFLOW.md` is both an example and the live runtime contract: YAML front matter configures
the run (tracker, workspace root, hooks, agent limits, Codex sandbox policy) and the Markdown body
is the Liquid-templated prompt sent to Codex each turn. `.codex/skills/` holds repo-local Codex
skills (`commit`, `push`, `pull`, `land`, `linear`, `debug`) that the workflow prompt references.

## Commands

All development happens in `elixir/`. Elixir 1.19.x / OTP 28, managed via `mise`.

```bash
cd elixir
mise install                 # install Elixir/Erlang toolchain
mise exec -- mix setup       # fetch deps

make all                     # FULL gate: build, fmt-check, lint, coverage, dialyzer (run before handoff)
make test                    # ExUnit only
mix test path/to/file_test.exs            # single test file
mix test path/to/file_test.exs:42         # single test at line 42
make fmt                     # auto-format
make lint                    # specs.check + credo --strict
mix specs.check              # enforce @spec on public functions (see Required rules)
make e2e                     # LIVE end-to-end: creates real Linear resources, runs real codex (needs LINEAR_API_KEY)
```

Run the service: `mise exec -- ./bin/symphony ./WORKFLOW.md` (build first with `mix build`, which
is `escript.build`). `--port N` enables the Phoenix dashboard/JSON API; `--logs-root DIR` redirects
logs (default `./log`).

## Required rules (enforced by CI)

- Public functions (`def`) in `lib/` need an adjacent `@spec`. `defp` specs optional; `@impl`
  callbacks exempt. Validated by `mix specs.check`.
- Test coverage threshold is **100%** (`mix test --cover`); modules genuinely outside coverage are
  explicitly listed in `mix.exs` under `test_coverage: ignore_modules`. Adding a new top-level
  module usually means adding tests, not adding it to that ignore list.
- Keep the implementation consistent with `SPEC.md`. The implementation may be a superset but must
  not conflict; when a change alters intended behavior, update `SPEC.md` in the same change.
- PR bodies must follow `.github/pull_request_template.md` exactly — validate with
  `mix pr_body.check --file <path>`.
- Follow `elixir/docs/logging.md`: issue-scoped logs carry `issue_id` + `issue_identifier`;
  Codex-session logs carry `session_id`.

## Architecture

OTP supervision tree (`SymphonyElixir.Application`, `one_for_one`):
`Phoenix.PubSub` → `Task.Supervisor` → `WorkflowStore` → `Orchestrator` → `HttpServer` →
`StatusDashboard`.

The core control loop:

- **`Orchestrator`** (`orchestrator.ex`, the largest/most critical module) — a `GenServer` running
  the poll loop. It holds all runtime state in its `State` struct: `running`, `completed`,
  `claimed`, `blocked`, `retry_attempts`, plus aggregated Codex token/rate-limit totals. It decides
  which issues to dispatch (respecting `max_concurrent_agents` and `required_labels`), handles
  continuation retries, terminal-state cleanup, and worker-exit reconciliation. This module is
  stateful and concurrency-sensitive — **preserve retry, reconciliation, and cleanup semantics**.
- **`Tracker`** is the adapter boundary (`tracker.ex`); `Linear.Adapter` + `Linear.Client` (GraphQL
  via `req`) are the real backend, `Tracker.Memory` is the in-memory adapter for tests. `Linear.Issue`
  is the normalized issue struct.
- **`Workspace`** creates the isolated per-issue directory under the configured workspace root and
  runs `hooks.after_create` / `before_remove`. **Workspace safety is critical**: Codex turn cwd must
  never be the source repo, and workspaces must stay under the configured root. `PathSafety`
  canonicalizes/validates paths; `SSH` runs hooks/turns on remote workers when configured.
- **`AgentRunner`** runs a single issue end-to-end: builds the prompt (`PromptBuilder`) and drives
  one Codex session.
- **`Codex.AppServer`** is the JSON-RPC 2.0 client speaking to `codex app-server` over stdio.
  `Codex.DynamicTool` serves the client-side `linear_graphql` tool so repo skills can make raw
  Linear GraphQL calls during a session.

Config & workflow:

- **`Config`** is the single accessor for runtime settings — **add config access here, not ad-hoc
  env reads**. `Config.Schema` validates/normalizes the front matter (defaults, sandbox policy,
  path/`$VAR` expansion).
- **`Workflow`** parses `WORKFLOW.md` (YAML front matter + Liquid body via `solid`).
  **`WorkflowStore`** caches the last-known-good workflow and hot-reloads on file change; a bad
  reload keeps the previous good config running and logs the error (but a bad config at *startup*
  prevents boot).

Observability (`lib/symphony_elixir_web/`): optional Phoenix/Bandit stack, only started when a port
is configured. LiveView dashboard at `/`, JSON API at `/api/v1/state`, `/api/v1/<issue_identifier>`,
`/api/v1/refresh`. `StatusDashboard` separately renders a terminal UI of orchestrator/worker state.
`blocked` issues live only in memory — restarting the orchestrator clears them.

## Conventions

- Follow existing module/style patterns in `lib/symphony_elixir/*`; keep changes narrowly scoped and
  avoid unrelated refactors.
- When behavior/config changes, update docs in the same PR: root `README.md` (concept),
  `elixir/README.md` (run instructions), `WORKFLOW.md` (config contract), and `SPEC.md` (behavior).
