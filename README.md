# llmvet

llmvet is a local code-review tool for LLM/agent harnesses. An agent runs
`llmvet` after making changes; a human reviews them in a browser, leaves
inline comments, and either submits the review (returning the comments as a
prompt for the agent) or approves the changes, with or without notes.

llmvet has two parts:

- **The service** (`llmvet serve`): a daemon on the reviewer's host, usually
  started by a systemd user socket. It serves the review UI at
  `http://127.0.0.1:7417`, holds every open review, its comments and caches,
  and builds the prompt. It never reads a repository or runs Git.
- **The client** (`llmvet [RANGE]`): runs where the repository is (the host,
  an escrow, an agent's container), registers a review with the service,
  answers its questions from the repository, waits for the reviewer's
  decision, prints it and exits.

## Usage

### Agent harness

With the service running, the agent runs the client in the repository:

```
llmvet --json                 # the uncommitted changes
llmvet --json main..          # main..HEAD and the uncommitted changes
llmvet --json main..feature   # main..feature, the uncommitted changes excluded
```

It blocks until the reviewer decides, then prints one JSON object on stdout:

```json
{
  "decision": "submit",
  "review_id": "r_…",
  "url": "http://127.0.0.1:7417/r/r_…",
  "scope": {"requested": "main..", "base": "…", "head": "…", "branch": "…"},
  "text": "The reviewer left the following comments …",
  "overall": "…",
  "comments": [{"view": "…", "view_label": "…", "path": "…", "side": "new",
                "start_line": 2, "end_line": 2, "line_kinds": "added",
                "anchor_text": ["…"], "outdated": false, "body": "…"}]
}
```

Read `decision`, never the exit code or whether stdout is empty:

| `decision` | Meaning | `text` |
|---|---|---|
| `submit` | Comments to address | The review prompt |
| `approve` | No changes required; `text` holds the notes when there are any | Empty, or the notes |
| `discard` | The reviewer discarded the review | Empty |

Without `--json`, stdout holds `text` only. stderr gets one line when the
review is registered, `llmvet: review <id> open at <url>`, and nothing else
in the normal case.

### Exit codes

| Code | Without `--exit-code` | With `--exit-code` |
|---|---|---|
| 0 | Submit or approve | Approve |
| 1 | — | Submit |
| 130 | Discarded in the UI, or the client was interrupted (Ctrl-C) | Same |
| 1 (2 with `--exit-code`) | An error: usage, Git, the service unreachable, an unknown review | Same |

### Manual

Run the client yourself and read the prompt from the terminal:

```
llmvet main..        # prints the prompt with the comments when you submit
```

`llmvet open` opens the review UI in your browser, logged in. The review
list is at `http://127.0.0.1:7417/`; each review lists its comments, and a
finished review keeps its prompt with a Copy button.

If the client is interrupted, `llmvet --review <id>` reattaches to the
review and receives the decision. Only the credential that registered the
review can reattach to it.

### Ranges

| Argument | Commits in scope | Uncommitted changes |
|---|---|---|
| none | none | yes |
| `A..` | `A..HEAD` | yes |
| `A..B` | `A..B` | yes when `B` is `HEAD`, no otherwise |

Anything else is a usage error.

## The service

```
llmvet serve [--demo] [--dev-origin URL] [--ui HOST:PORT]
```

- `--demo` adds an in-memory review with the sample data of
  `open-design/review-data.js`, for looking at the UI without a repository.
  Run `just demo-data` after changing that file.
- `--dev-origin URL` lets the UI accept requests from a development server
  (`npm run dev` in `web/`, which proxies `/api` to the daemon). Development
  only.
- `--ui` binds the UI elsewhere than the configured address. The cookie
  that logs the browser in travels over plain HTTP, so keep it on the
  loopback address.

### Addresses and credentials

| Listener | Default | Who may connect | Credential |
|---|---|---|---|
| UI | `http://127.0.0.1:7417` | The reviewer's browser | A session cookie, `llmvet open` logs in |
| Client socket `host` | `$XDG_RUNTIME_DIR/llmvet/client.sock` | Clients on the host | The socket, mode 0600: **trusted** |
| Client socket `sandboxes` | `$XDG_RUNTIME_DIR/llmvet/sandbox.sock` | Containers, by bind mount | The socket: **untrusted** |
| Client TCP | off | Containers that can't mount a socket | A token: `llmvet token create <name> [--untrusted]` |

The configuration is `$XDG_CONFIG_HOME/llmvet/config.json`; the defaults
need no file:

```json
{
  "ui": "127.0.0.1:7417",
  "client_sockets": [
    { "path": "$XDG_RUNTIME_DIR/llmvet/client.sock",  "name": "host",      "trusted": true },
    { "path": "$XDG_RUNTIME_DIR/llmvet/sandbox.sock", "name": "sandboxes", "trusted": false }
  ],
  "client_tcp": ""
}
```

The client finds the service through `LLMVET_SERVER` (`unix:/path/to/socket`
or `http://host:port`), defaulting to the `host` socket, and sends
`LLMVET_TOKEN` as its token on TCP. A review is visibly marked with the
credential that registered it and whether that credential is trusted: a
review registered on the sandbox socket is shown as "sandboxes · untrusted",
whatever the client says about itself.

**Never bind-mount `client.sock` into a sandbox**: that hands the sandbox the
trusted `host` credential.

### Tokens

```
llmvet token create <name> [--untrusted]   # prints the token once
llmvet token list
llmvet token revoke <name>
```

The daemon keeps only the hash of each token, in `tokens.json` next to the
config, and re-reads it when it changes.

### systemd user units

`packaging/systemd/` holds `llmvet.socket` and `llmvet.service`: the socket
unit owns the UI port and the `host` socket and starts the daemon on the
first connection. Install both in `~/.config/systemd/user/`, point
`ExecStart` at the binary, then:

```
systemctl --user daemon-reload
systemctl --user enable --now llmvet.socket
```

The daemon takes the sockets systemd passes it (`LISTEN_FDS`) and creates
the others its configuration names, such as the sandbox socket. Reviews are
kept under `$XDG_STATE_HOME/llmvet/reviews/` for the life of the review and
survive a restart.

### Containers

Give the container the untrusted socket and tell the client where it is:

```
-v /run/user/<uid>/llmvet/sandbox.sock:/run/llmvet/sandbox.sock
LLMVET_SERVER=unix:/run/llmvet/sandbox.sock
```

The daemon never reads a file or runs a command on the host: everything
about the repository comes from the client, as untrusted input (sizes are
capped, ids are verified, blobs are rehashed), and a client on the sandbox
socket can't reach the UI or take over another credential's review.

A review from inside an agent's container is only as truthful as the agent
that runs the client: the UI marks it untrusted. A gate that decides what
to integrate should run a host-side client.

## Exit codes for scripts

Prefer `--json` and `decision`. `--exit-code` is for scripts that only
need the outcome: 0 approve, 1 submit, 130 discard, 2 error.

## Build

```
just web        # build the frontend bundle (writes internal/assets/dist/)
just build      # compile bin/llmvet with the bundle embedded
just demo-data  # regenerate internal/daemon/demo.json from open-design/review-data.js
just test       # run Go tests
just check      # build the web bundle, then go vet, go test and the share/ tests
just clean      # remove build artifacts
```

Node.js is required for `just web`. The Go binary is fully self-contained
once built.

## Releases

Every commit merged to `main` passes `check` and is then built as a snap and
published to the Snap Store's `edge` channel (`.github/workflows/snap.yml`).
The `release` workflow (`.github/workflows/release.yml`) releases such a
commit to the `stable` channel and creates the GitHub Release; it builds
nothing.

To release:

1. Bump `var Version` in `cmd/llmvet/main.go` and merge to `main`.
2. Wait for that commit's snap to reach the `edge` channel and test it
   (`sudo snap install llmvet --edge`).
3. Start the `release` workflow from the Actions tab with that version (and
   the commit's SHA as `ref`, if `main` has moved on since).

The workflow first checks that the version matches `var Version` and that the
store holds that commit for both `amd64` and `arm64` (adjust `--arches` in
the workflow to change that set; a missing architecture fails the release
rather than shipping a partial set). Only then does it release those store
revisions to `stable`, create and push the tag (`v0.2.0` for version
`0.2.0`), and draft the GitHub Release with:

- `llmvet_<version>_<arch>.snap` — the published snap, per architecture
- `llmvet_<version>_<arch>` — the executable extracted from that snap
- `SHA256SUMS` — checksums over every attached file

A run that fails before the tag step leaves nothing behind: fix the cause and
start it again. If it fails after the tag was pushed, starting it again for
the same version and commit finishes the release without moving the tag.
Review the draft release and publish it when ready.

The released executables are byte-identical to what Snap Store users get —
they are extracted from the published snaps, not rebuilt.

With the snap, start the service by hand in a terminal, `llmvet serve`; it
keeps running while the terminal is open. Under the snap `XDG_RUNTIME_DIR`
is `/run/user/<uid>/snap.llmvet`, so the client sockets are in
`/run/user/<uid>/snap.llmvet/llmvet/`, where the snap's own `llmvet` finds
them without configuration. The snap ships no daemon of its own: a user
daemon in a snap is still experimental on snapd 2.78, and a snap that
declares one is refused until `sudo snap set system
experimental.user-daemons=true` is set. The systemd user units above are
for installs outside the snap.
