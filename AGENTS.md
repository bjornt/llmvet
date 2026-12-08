# AGENTS.md

## Overview

llmvet is a local code-review tool for LLM/agent harnesses. An agent invokes it after making changes; a human reviews the changes in a browser, leaves inline comments, and either submits the review (returning the comments as a prompt for the agent) or approves the changes, with or without notes.

- **Backend**: Go, standard library `net/http`, no web framework. Frontend assets embedded via `//go:embed`. Diffs from the `git` CLI, run by the client only.
- **Frontend**: React + TypeScript, Vite, Tailwind CSS, `react-diff-view` for diff rendering. The current UI is the phase 2 port of the phase 1 UI; phase 3 redesigns it (`docs/PLAN.md` §8).
- **Entry point**: `cmd/llmvet/`
- **Internal packages**: `internal/git` (command runner), `internal/review` (repository model: scope, stack, views, `GitSource`, run by the client), `internal/diff` (diff parsing), `internal/client` (the `llmvet [RANGE]` command: registers a review, answers the daemon's requests, prints the decision), `internal/daemon` (the service: listeners, credentials, reviews, caches, persistence, the client protocol), `internal/server` (the UI API over the daemon), `internal/prompt` (the prompt text and its sanitising), `internal/mcp` (MCP stdio server, a client of the daemon), `internal/browser`, `internal/assets` (embedded frontend), `internal/gittest` (temporary repositories for tests), `internal/llmvettest` (the daemon started in process for tests)

## Build

```sh
just web        # build frontend bundle (writes internal/assets/dist/)
just build      # compile bin/llmvet (runs just web first; //go:embed requires dist/)
just demo-data  # regenerate internal/daemon/demo.json from open-design/review-data.js
just clean      # remove build artifacts
```

Node.js is required for `just web`. The Go binary is fully self-contained once built.

## Test

```sh
just test   # runs go test ./...
```

## Check

```sh
just check  # builds the web bundle, then runs go vet, go test and the share/ tests
```

Git behaviour is tested against real temporary repositories built in the test (`internal/gittest`), never against mocked Git output. The daemon is tested against a fake `Source` and a fake client speaking the protocol (`internal/daemon/protocol_test.go`), and end to end with the real client and a temporary repository (`internal/client`). Tests isolate themselves from the user's Git configuration (`gittest.Isolate`) and from the user's llmvet configuration (temporary `XDG_*` directories). The SSH signature test skips with a message when `ssh-keygen` is missing.

## Commands

- `llmvet serve [--demo] [--dev-origin URL] [--ui HOST:PORT]`: the daemon. `--demo` adds the sample review of `open-design/review-data.js`.
- `llmvet [--exit-code] [--json] [RANGE]`: the client; `llmvet --review <id>` reattaches.
- `llmvet open`: opens the UI, logged in.
- `llmvet token create|list|revoke`.
- `llmvet mcp`: the MCP server (`start_review`, `wait_for_review`).

When a test needs the daemon, start it with `llmvettest.Start`, which gives it temporary configuration and state directories, a loopback UI listener and two client sockets (`Client` trusted, `Sandbox` untrusted).
