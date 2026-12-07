# AGENTS.md

## Overview

llmvet is a local code-review tool for LLM/agent harnesses. An agent invokes it after making changes; a human reviews the diff in a browser, leaves inline comments, and either submits the review (returning comments as a prompt for the agent) or approves without changes.

- **Backend**: Go, standard library `net/http`, no web framework. Frontend assets embedded via `//go:embed`. Diffs from `git` CLI.
- **Frontend**: React + TypeScript, Vite, Tailwind CSS, `react-diff-view` for diff rendering.
- **Entry point**: `cmd/llmvet/`
- **Internal packages**: `internal/git` (command runner), `internal/review` (repository model: scope, stack, views, `GitSource`), `internal/diff` (diff parsing), `internal/server` (HTTP API), `internal/mcp` (MCP stdio server), `internal/browser`, `internal/assets` (embedded frontend), `internal/gittest` (temporary repositories for tests)

## Build

```sh
just web    # build frontend bundle (writes internal/assets/dist/)
just build  # compile bin/llmvet (runs just web first; //go:embed requires dist/)
just clean  # remove build artifacts
```

Node.js is required for `just web`. The Go binary is fully self-contained once built.

## Test

```sh
just test   # runs go test ./...
```

## Check

```sh
just check  # builds the web bundle, then runs go vet and go test
```

Git behaviour is tested against real temporary repositories built in the test (`internal/gittest`), never against mocked Git output. Tests isolate themselves from the user's Git configuration (temporary `HOME`, `GIT_CONFIG_GLOBAL`, `GIT_CONFIG_NOSYSTEM`). The SSH signature test skips with a message when `ssh-keygen` is missing.
