# llmvet implementation plan

Status: **draft, complete**. This plan turns [VISION.md](VISION.md) and
[UX.md](UX.md) into an implementation, checked against the current code:
the architecture (a host daemon and a repo-side client), the backend model,
the client protocol, the UI API, comments and anchoring, output, hardening,
the UI, and the order of work (9).

## 0. Current state

What the code does today, and what replaces it. Phase 1 (9.3, release
0.4.x) is done; "Today" describes the code since then.

| Area | Today | Replaced by |
|---|---|---|
| Process model | `llmvet` starts an HTTP server on a random port, opens the browser, blocks until submit/approve, exits | A long-running daemon (`llmvet serve`) and a client (`llmvet [RANGE]`) that runs in the repository (1) |
| Git access | `review.GitSource` through `internal/git`: one `git diff --patch-with-raw -z` per view, working-tree files read through one `os.Root` (2, 7) | The same code, running in the client instead of the one-shot server (2) |
| Parsing | `internal/diff/diff.go` `Parse`: raw entries paired with their patches, modes, blob ids, quoted paths (7.3) | Unchanged |
| Server seam | `review.Source`, implemented locally by `review.GitSource` | `remoteSource` in the daemon, asking the client (2.6) |
| API | `GET /api/diff?staged=`, `POST /api/submit`, `POST /api/approve`; every request checked for `Host` and `Origin` | Client protocol (3) and UI API (4) |
| Comments | Held only in the browser; lost on reload | Held and persisted by the daemon (5) |
| CLI | No positional arguments | `llmvet serve`, `llmvet [flags] [RANGE]`, `llmvet open` |
| MCP | `server.New(GitSource, …)` in `internal/mcp/mcp.go` | The MCP server becomes a client of the daemon |

Two problems in the one-shot API that this plan removes:

- **Cross-site approval** (fixed in 0.4.x). Before, `/api/approve` accepted
  `GET` (unused by the frontend) and a body-less `POST`, which browsers
  send cross-origin without a preflight, and the server checked neither
  `Origin` nor `Host`, so any web page in the reviewer's browser could
  approve the review if it found the port. Now only the frontend's `POST`
  approves, and every request must name the server by an IP literal or
  `localhost`, on any port: a wildcard bind (`--host 0.0.0.0`, reachable
  through the machine's own addresses) and a port forward both work, while
  every other hostname is refused, because DNS rebinding needs one. An
  `Origin` header, when a browser sends one, must be the page's own. The UI
  API's authentication (4.1) replaces these checks.
  A page opened through one of those addresses over plain http is not a
  secure context, so the frontend gives its comments ids without
  `crypto.randomUUID`, which only secure contexts offer.
- **Reload loses the review.** Comments live only in React state.

## 1. Architecture

### 1.1 Components

```mermaid
flowchart LR
  subgraph host["Reviewer's host"]
    Browser["Browser<br/>review UI"]
    Daemon["llmvet serve<br/>daemon: reviews, comments,<br/>caches, prompt"]
    HostClient["llmvet RANGE<br/>(host checkout, my-workshop escrow)"]
  end
  subgraph container["Agent container (optional)"]
    Agent["Coding agent"]
    Client["llmvet RANGE<br/>(client)"]
    Repo[("Git repository")]
  end
  Browser -- "UI API (4)<br/>127.0.0.1:7417" --> Daemon
  Client -- "client protocol (3)<br/>unix socket or TCP" --> Daemon
  HostClient -- "client protocol (3)" --> Daemon
  Agent -- runs --> Client
  Client -- "git, reads" --> Repo
```

- **Daemon** (`llmvet serve`): always running on the reviewer's host, e.g. as
  a systemd user service. Serves the review UI at a fixed address, holds every
  open review, its comments and caches, and formats the prompt. **It never
  reads a repository or runs Git**; all repository data comes from clients.
- **Client** (`llmvet [flags] [RANGE]`): runs where the repository is: on the
  host, in the my-workshop escrow, or inside the agent's container. It
  resolves the scope, registers a review with the daemon, answers the
  daemon's data requests from the repository, waits for the reviewer's
  decision, then prints the prompt and exits with the decision's exit code.
  To the agent and to scripts it behaves like today's `llmvet`.
- **`llmvet open`**: opens the UI in the reviewer's browser, logged in
  (4.1). Host only.
- **`llmvet mcp`**: the MCP server is a client too: `start_review` registers
  a review, `wait_for_review` waits for the decision.

### 1.2 The daemon pulls from the client

The daemon asks the client for exactly what the UI needs (the stack, one
view's diff, some blobs) over a connection the client opens. The client runs
the Git commands, so the model in section 2 runs unchanged, just in a
different process.

Rejected alternative: the client pushes the repository data (a Git bundle
of the range plus snapshot commits for the index and working tree) and the
daemon computes diffs itself. It would let a review outlive the client
completely, but the first upload of a repository is the size of its history,
the daemon would need Git and would process untrusted objects on the host,
and every view is still computed on demand anyway. The daemon's caches
(1.5) recover most of the benefit: everything the reviewer has already seen
stays readable after the client goes away.

### 1.3 Addresses and credentials

| Listener | Default | Who | Authentication |
|---|---|---|---|
| UI | `http://127.0.0.1:7417` (fixed, configurable) | The reviewer's browser | Login cookie, `Host` and `Origin` checks (4.1) |
| Client socket `host` | `$XDG_RUNTIME_DIR/llmvet/client.sock`, mode `0600` | Clients on the host | The socket is the credential (1.6), trusted |
| Client socket `sandboxes` (configured) | e.g. `$XDG_RUNTIME_DIR/llmvet/sandbox.sock` | Containers, by bind mount | The socket is the credential, untrusted |
| Client TCP (off by default) | e.g. the container bridge address | Containers that can't mount a socket | Named token (`Authorization: Bearer`, 1.6) |

- UI and client endpoints are on **separate listeners**. A client can't
  reach the UI API at all, so nothing a client sends can approve, comment or
  read another review.
- Review URLs are predictable and carry no secret:
  `http://127.0.0.1:7417/r/<review-id>`. The client prints the URL; the
  reviewer's browser already holds the login cookie.
- The client finds the daemon through `LLMVET_SERVER` (`unix:/path` or
  `http://host:port`) and `LLMVET_TOKEN`, defaulting to the `host` socket.

### 1.4 Trust

- The daemon and the browser are trusted. **Everything a client sends is
  untrusted input**: sizes are capped, structures validated, strings
  displayed as text.
- A client on the reviewer's host (a checkout, the my-workshop escrow) is
  trusted to report the repository truthfully.
- **A client inside the agent's container is controlled by the agent.** The
  agent can replace the binary or answer the daemon's requests with made-up
  data. Reviewing through it is fine as a feedback loop, but it proves
  nothing about the commits that end up integrated. A gate that decides what
  to integrate (`my-workshop changes exec llmvet --exit-code … && pull`) must
  run a host-side client against the escrow, as the handoff already does.
- The UI shows which credential registered a review (1.6) and whether it's
  trusted, so a review from a container is visibly "reported by the agent's
  environment". The client's self-reported host label is shown as a
  secondary claim.
- Because the daemon never reads the filesystem, a hostile repository can't
  make the host leak files: a symlink to `~/.ssh/id_ed25519` inside a
  container points at the container's file system. The client is still
  hardened (7), since a host-side client runs on the host.

### 1.5 Review lifecycle

```mermaid
stateDiagram-v2
  [*] --> Open: client registers
  Open --> Disconnected: no poll for 60 s
  Disconnected --> Open: client reconnects
  Open --> Finished: reviewer submits / approves
  Disconnected --> Finished: reviewer submits / approves
  Open --> Aborted: client interrupted (Ctrl-C) or reviewer discards
  Disconnected --> Aborted: reviewer discards
  Finished --> [*]
  Aborted --> [*]
```

- **Open**: the client is polling (3.2); views load live.
- **Disconnected**: the client stopped polling (agent killed, container
  stopped). Comments and everything cached stay readable; views that weren't
  loaded, and changes to the index or working tree, can't be fetched. The
  reviewer can still finish; the prompt is available through Copy, and a
  reconnecting client (same review id) receives the decision.
- **Finished / Aborted**: read-only, listed on the home page, kept for
  `retention_days` in `config.json` (default 14, 0 keeps them) in memory
  and on disk, then removed.
- Closing the browser tab no longer aborts anything: the review stays open
  in the daemon. Aborting is an explicit "Discard review" action in the UI,
  or Ctrl-C in the client.
- The daemon caches: commit metadata by SHA, diffs of commit views by view
  and options (both immutable), and blobs by object id (content-addressed,
  so also immutable). Uncommitted views are cached until the client
  reports a change of the repository's content; with the client away,
  the cached ones serve and are marked stale. Reviews, comments, and the blobs comments are anchored
  to are persisted under `$XDG_STATE_HOME/llmvet/`, so a daemon restart loses nothing a
  comment needs.

### 1.6 Client credentials

Every client connection is authenticated by a **credential**, and every
credential has a **name** and a **trust flag**, both set on the host by the
reviewer. The daemon stamps each review with the credential that
registered it. A client can't choose or claim either; what it reports
about itself (host label, repository path) is displayed as a claim.

| Kind | Created by | Used on |
|---|---|---|
| Socket | An entry in the daemon's config; each client socket is one credential | Unix sockets, by file permission and bind mount |
| Token | `llmvet token create <name> [--untrusted]`; prints `llmvet_<random>` once, stores only its SHA-256 | The TCP client listener, as `Authorization: Bearer` |

```json
{
  "ui": "127.0.0.1:7417",
  "client_sockets": [
    { "path": "$XDG_RUNTIME_DIR/llmvet/client.sock",  "name": "host",      "trusted": true },
    { "path": "$XDG_RUNTIME_DIR/llmvet/sandbox.sock", "name": "sandboxes", "trusted": false }
  ],
  "client_tcp": "",
  "retention_days": 14
}
```

`$XDG_CONFIG_HOME/llmvet/config.json`; tokens live in `tokens.json` next to
it (hashes only) and are re-read when a token doesn't match, so creating one
needs no restart. `llmvet token list` and `llmvet token revoke <name>` manage
them.

What the name and the flag are used for:

- **Display.** The review list and header show "sandboxes · untrusted" or
  "host · trusted" from the credential, not from anything the client says.
- **Trust.** A review is trusted only if its credential is. A sandbox can't
  make its review look like it came from the host checkout.
- **Isolation.** Reattaching to a review (3.3) needs the credential that
  registered it, so one credential can't take over another's review. Within
  one shared credential, reviews are separated only by their client keys
  and unguessable review ids.
- **Revocation and limits.** Revoking a token closes its connections; its
  open reviews become disconnected, comments kept. Quotas (7.6) apply per
  credential.

**Never bind-mount `client.sock` into a sandbox**: that hands the sandbox
the trusted `host` credential. Containers get the untrusted `sandboxes`
socket (one shared credential, no per-sandbox setup), or a token each when
per-sandbox names and revocation are worth injecting a different
`LLMVET_TOKEN` into each sandbox.

## 2. Backend model (runs in the client)

### 2.1 Scope

The scope is what the command line asked for. The client parses and
validates it before contacting the daemon, and keeps it as **expressions**,
because `HEAD` and branch names move while the review is open (UX.md §5.8).

| Argument | Base expression | Tip expression | Uncommitted layers |
|---|---|---|---|
| (none) | none (no commits in scope) | `HEAD` | yes |
| `A..` | `A` | `HEAD` | yes |
| `A..B`, `B` resolves to `HEAD`'s commit | `A` | `B` | yes |
| `A..B` otherwise | `A` | `B` | no |

- Expressions resolve with
  `git rev-parse --verify --end-of-options <expr>^{commit}`, so branches,
  tags, SHAs and `@{upstream}` work and nothing is parsed as an option.
- Anything else (`A...B`, several arguments, a bare `A`) is a usage error
  before the client connects.
- The **base commit** is `git merge-base <base> <tip>`, so a base branch
  that moved on doesn't show its own changes in reverse.
- Whether uncommitted layers are included is re-evaluated on every stack
  request for the `A..B` form, since `HEAD` can move onto or off `B`.

```go
// package review
type Scope struct {
	Requested string // as typed, for display: "main..", "" for none
	BaseExpr  string // "" when there is no range
	TipExpr   string // "HEAD" or the B of A..B
}
```

### 2.2 Stack

The stack is the scope resolved at one moment: the layers newest first, as
the UI's stack column shows them (UX.md §3.1).

```go
type Stack struct {
	Fingerprint string
	Head        string        // HEAD's commit SHA
	Branch      string        // short branch name, "" when detached
	Uncommitted *Uncommitted  // nil when the scope excludes the working tree
	Commits     []Commit      // newest first; first-parent chain from tip down to base, base excluded
	Base        *Commit       // nil when there is no range
	MoreHistory bool          // first-parent history continues below Base (or below HEAD with no range)
}

type Uncommitted struct {
	Staged   LayerStats // HEAD → index
	Unstaged LayerStats // index → working tree, untracked files included
}

type LayerStats struct {
	Files, Added, Deleted int
	Untracked             int // Unstaged only; counts paths, a directory holding a repository included
}

type Commit struct {
	SHA, Short string
	Parents    []string // len > 1: merge; the view diffs against Parents[0]
	Subject    string
	Body       string
	Author     Person
	Committer  Person
	Signature  Signature
	Stats      LayerStats
}

type Person struct {
	Name, Email string
	Date        time.Time
}

type Signature struct {
	Status string // pending, good, bad, untrusted, expired, expired-key, revoked-key, unverifiable, none
	Signer string // %GS
	Key    string // %GK
}
```

- Commits: `git log --first-parent -z` with NUL-separated fields in a fixed
  order, body last, and `-c log.showSignature=false` so a user config can't
  inject signature text into the parsed output. Git output stops at a NUL in
  a message, so NUL can't appear inside a field; any other separator (such
  as `%x1f`) could be forged by a commit subject. Following first parents
  keeps the stack linear; a merge is one layer, diffed against its first
  parent.
- **Signatures are checked lazily.** Checking runs `gpg` or `ssh-keygen` and
  is slow, so the stack reports `pending` and the client checks in the
  background (`git log -1 -z --format=%G?%x00%GS%x00%GK <sha>`), newest
  commits first. Results are cached by SHA; a later stack reports them. The
  checks use the keyring and `gpg.ssh.allowedSignersFile` of whoever runs
  the client: for a trusted verdict that means a host-side client.
- Commit metadata and stats are cached by SHA in the client as well.
- Uncommitted stats come from `git diff --numstat -z --cached`,
  `git diff --numstat -z`, and the untracked list, on each request.
- The **fingerprint** hashes HEAD, the commit SHAs, the base, the raw
  output behind the uncommitted stats, the blob ids of the staged files
  (`git diff --cached --raw`), and the kind, size and modification time
  of each unstaged and untracked path: the line counts alone don't
  notice an edit that keeps them. The client computes it every 2
  seconds and tells the daemon when it changes (3.2).

History outside the scope (UX.md §3.5) comes in pages, walking
`git log --first-parent` from below the stack's base with a range (the
merge-base of the resolved base and tip, so no page holds a commit of the
stack), or from HEAD with no range:

```go
History(ctx, before string, limit int) (commits []Commit, more bool, err error)
```

### 2.3 Views

A view is a contiguous selection within one group of the stack (UX.md
§3.2), with one representation used in both protocols, in URLs, and in
comment anchors:

```go
type View struct {
	Kind string // "commits", "staged", "unstaged", "uncommitted"
	From string // commits only: full SHA of the oldest commit
	To   string // commits only: full SHA of the newest commit; From == To for one commit
}
```

String form, for URLs and the `v` parameter: `staged`, `unstaged`,
`uncommitted`, `<from>` for one commit, `<from>-<to>` for an inclusive run
of commits.

**Notation for people and agents** (decided): the UI labels a run of commits
`a1b2c3d–e4f5a6b (4 commits)`; the prompt uses the exact Git range,
`a1b2c3d^..e4f5a6b`, plus the count. Git's own `a1b2c3d..e4f5a6b` would
exclude `a1b2c3d`, which an agent would read literally.

Every view has an **old side** and a **new side**, each a concrete version.
Comment anchors and line translation (5) refer to these versions.

| View | Old side | New side | Git command (plus common flags) |
|---|---|---|---|
| commits `F`–`T` | `F^1`, or the empty tree when `F` is a root commit | `T` | `git diff <F^1> <T>` |
| staged | `HEAD` | index | `git diff --cached` |
| unstaged | index | working tree | `git diff` + untracked files |
| uncommitted | `HEAD` | working tree | `git diff HEAD` + untracked files |

A path with unresolved conflict markers has status `unmerged` in every view
that lists it. Git prints no patch for it. Against the index or a commit it
is a `U` entry followed by a `* Unmerged path` note. Against the working tree
it is a combined `::` entry carrying the "ours" and "theirs" stages when both
exist (a content or add/add conflict), with nothing after it, and a `U`
entry with a note otherwise (a modify/delete or rename/rename conflict). One
diff can hold both kinds, so the kind of entry decides what follows it. The
staged view lists it without hunks. The unstaged view asks Git for one more
diff, that of the working-tree file with its markers against the "ours"
stage (one command per path, with a literal pathspec). When Git can't
produce that diff, the path stays unmerged without hunks and the view
carries `unmerged_diff_unavailable`. The uncommitted view needs nothing
extra: Git prints that diff itself, as a modification, because `HEAD` holds
"ours". Git prints a combined diff (`diff --cc`) only when `-c` or `--cc` is
passed, which the client never does, so no combined entry is followed by
patch text.

```go
type Version struct {
	Kind string // "commit", "index", "worktree", "empty"
	SHA  string // the commit for "commit"; HEAD's SHA when the side is HEAD
}
```

- **Validation.** A commits view requires `T`'s first-parent chain to reach
  `F`. Views on commits outside the scope are allowed (history expansion);
  views are defined by SHAs, not positions, so they stay valid as the stack
  changes.
- **Common flags** on every diff are fixed regardless of user config (7.2):
  `--no-color --no-ext-diff --no-textconv --text -M --full-index -U<n>
  --end-of-options`, with `GIT_OPTIONAL_LOCKS=0` in the environment so the
  client never takes `index.lock` while the agent uses Git.
- Git runs with `-C <toplevel>` from `git rev-parse --show-toplevel`, not
  the process cwd.

### 2.4 View diff

```go
type ViewDiff struct {
	View        View
	Label       string // "a1b2c3d Add OAuth callback handler", "Staged", "a1b2c3d–e4f5a6b (4 commits)"
	Description string // "4 commits a1b2c3d–e4f5a6b; uncommitted changes not included" (UX.md §5.3)
	Old, New    Version
	ETag        string
	Files       []diff.File
}
```

`diff.File` gains:

| Field | Purpose |
|---|---|
| `old_mode`, `new_mode` | `100644`, `100755`, `120000` (symlink), `160000` (submodule) |
| `old_oid`, `new_oid` | Git object id of each side's content, **including working-tree content** (2.5). The daemon's blob cache and comment anchoring rely on every side having one |
| `kind` | `text`, `binary`, `symlink`, `submodule`, `special` (FIFO etc.), `too_large`, `nested` (an untracked directory holding a repository) |
| `size` | Bytes, for `too_large` and binary files |
| `untracked` | Replaces today's top-level `untracked` list |
| `converted` | The working-tree side's content is converted for the diff (7.4); it has no blob id |
| `lossy` | Content isn't valid UTF-8; invalid bytes were replaced by U+FFFD (7.3) |

`ViewDiff` also carries `Warnings []string` (`gitattributes_changed`, 7.4;
`unmerged_diff_unavailable`, 2.3) and `TooLarge bool`: the view's diff
exceeded the client's output cap, so it has no files and the UI shows it as
too large. `Stack` carries `Warnings` too.

`DiffOptions` has `Context` (lines around each change, 0 to 50, 3 by
default) and `Whitespace` (`""`, or `"ignore"` for `git diff -w`).

### 2.5 Blobs

for expanding context. Every version is named by its Git object id:

- Commit and index sides: the blob ids from the diff (`--full-index`).
- Working-tree side: the raw entry names no id for working-tree content
  (Git prints zeros), so the client reads the file itself and computes the
  id Git would give the content (`blob <size>\0<content>`, hashed with the
  repository's object format, SHA-1 or SHA-256) without writing to the
  object store. For a symlink, the content is the link target, as Git
  stores it. A converted file and an untracked file above 1 MiB get no id;
  a binary file has the id of its content like any other.
- `Blobs(ids)` returns content for ids the client can produce: from the
  object store (`git cat-file --batch`), or from the working-tree file whose
  content currently hashes to that id. Content above 1 MiB isn't sent; those
  files get no line translation.

Because blobs are content-addressed, the daemon can cache and persist them
without trusting the client: it rehashes what it receives and rejects
mismatches.

### 2.6 The source interface

```go
// package review
type Source interface {
	Stack(ctx context.Context) (*Stack, error)
	History(ctx context.Context, before string, limit int) ([]Commit, bool, error)
	Diff(ctx context.Context, v View, opts DiffOptions) (*ViewDiff, error)
	Blobs(ctx context.Context, ids []string) (map[string][]byte, error)
}
```

- `review.GitSource` implements it in the client against the repository.
- The daemon implements it as `remoteSource`, which forwards each call to
  the review's client over the client protocol and answers from its caches
  where it can.
- The daemon's UI API is written against `Source`, so server tests inject a
  fake `Source`, as they do today. `GitSource` is tested against real
  temporary repositories (commits, merges, root commits, staged, unstaged,
  untracked, signatures).

```text
internal/git      command runner: -C toplevel, common flags, env, -z parsing
internal/review   Scope, Stack, View, ViewDiff, Source, GitSource
internal/diff     unified-diff parser (extended), File/Hunk/Line types
internal/client   registers a review, serves the daemon's requests, waits for the decision
internal/daemon   listeners, reviews, remoteSource, caches, persistence
internal/server   UI API over Source; comments; prompt formatting
internal/linemap  line translation between two blobs (5.4)
```

`/api/diff`, `/api/submit`, `/api/approve` and the interim JSON mapping of
`/api/diff` are removed, not kept alongside.

## 3. Client protocol

HTTP/1.1 with JSON, on the client listeners only (1.3). Standard library
only: long-polling instead of WebSockets.

### 3.1 Register

`POST /v1/reviews`

```json
{
  "protocol": 1,
  "client_version": "0.5.0",
  "host_label": "sandbox-oauth-1",
  "repo": { "name": "payments-api", "toplevel": "/work/payments-api", "branch": "agent/oauth-refresh" },
  "scope": { "requested": "main..", "base_expr": "main", "tip_expr": "HEAD" },
  "title": ""
}
```

Response:

```json
{ "review_id": "r_8k2f", "client_key": "…", "url": "http://127.0.0.1:7417/r/r_8k2f" }
```

The `client_key` authorizes the following calls for this review only. The
client prints the URL on stderr, as today's "Open … to review" line.

### 3.2 Poll

`POST /v1/reviews/{id}/poll` with `Authorization: Bearer <client_key>`. One
call delivers the client's answers and events, then waits up to 25 seconds
for new requests or a decision. A call that carried answers or an event,
or acknowledges a decision, is answered at once: the client doesn't cut
such a call off, so waiting would hold back the next event for the
whole wait.

```json
{
  "responses": [
    { "id": 17, "result": { "…": "…" } },
    { "id": 18, "error": { "code": "not_found", "message": "unknown commit e4f5a6b…" } }
  ],
  "events": [ { "type": "stack_changed", "fingerprint": "7f3c…" } ]
}
```

Response:

```json
{
  "requests": [
    { "id": 19, "op": "diff", "args": { "view": "a1b2c3d…-e4f5a6b…", "context": 3, "whitespace": "" } },
    { "id": 20, "op": "blobs", "args": { "ids": ["3c4d…"] } }
  ],
  "decision": null
}
```

- Operations map one-to-one onto `Source`: `stack`, `history`, `diff`,
  `blobs`.
- The client keeps one poll outstanding. When its 2-second fingerprint
  check finds a change, it ends the outstanding poll early and sends the
  event. The daemon fetches the stack only when the UI is showing that
  review.
- A poll is also the heartbeat: no poll for 60 seconds marks the review
  **disconnected** (1.5).
- Limits: a response body of at most 32 MiB, a blob of at most 1 MiB;
  larger results are errors the UI shows as "too large".

### 3.3 Decision

When the reviewer finishes, the next poll response carries
`"decision": { "kind": "submit" | "approve" | "discard", "text": "…", "json": { … } }`.
The client acknowledges it with a final poll, prints the text (or the JSON
with `--json`) to stdout and exits with the decision's exit code (6.1).

`llmvet --review <id>` reattaches to an existing review: the agent's
process was killed, or the container restarted. The daemon accepts it only
from the credential that registered the review (1.6), issues a new client
key, and invalidates the old one. A finished review returns its decision at
once.

`DELETE /v1/reviews/{id}` (Ctrl-C in the client) marks the review aborted;
the client exits 130.

## 4. UI API

On the UI listener only (1.3). JSON, `GET` for reads, `POST`/`PATCH`/
`DELETE` for changes, no side effects on `GET`.

### 4.1 Authentication

- `llmvet open` (on the host) reads a secret from
  `$XDG_CONFIG_HOME/llmvet/ui-secret` (created by the daemon, mode `0600`)
  and opens `http://127.0.0.1:7417/login#<one-time code>`. The page posts the
  code; the daemon sets an `HttpOnly`, `SameSite=Strict` session cookie. The
  code is in the fragment, so it never reaches logs or `Referer` headers.
- Every API request needs the cookie. Requests that change state also need
  an `Origin` matching the UI's own, and every request needs a `Host` of
  `127.0.0.1:<port>`, `localhost:<port>` or `[::1]:<port>` (against DNS
  rebinding).
- Review URLs printed by clients contain no secret; an unauthenticated visit
  shows "run `llmvet open` to log in".

### 4.2 Endpoints

| Method and path | Purpose |
|---|---|
| `GET /api/reviews` | The home page: every review with repo, branch, scope, host label, trusted flag, state, comment count, times |
| `GET /api/reviews/{id}` | One review's header data plus its state, client liveness, current stack fingerprint, `stack_events` and `comments_version`; polled every 2 s |
| `GET /api/reviews/{id}/stack` | The stack (2.2); fetched when the fingerprint changes |
| `GET /api/reviews/{id}/history?before=<sha>&limit=<n>` | Older first-parent commits |
| `GET /api/reviews/{id}/view?v=<view>&context=<n>&whitespace=ignore` | A `ViewDiff`; `If-None-Match` → `304` |
| `GET /api/reviews/{id}/view/comments?v=<view>` | Where every comment in the review appears in this view (5.5) |
| `GET /api/reviews/{id}/comments` | All comments, including the overall comment |
| `POST /api/reviews/{id}/comments` | Create (5.2) |
| `PATCH /api/reviews/{id}/comments/{cid}` | Edit the body |
| `DELETE /api/reviews/{id}/comments/{cid}` | Delete |
| `GET /api/reviews/{id}/prompt?decision=submit\|approve` | The exact text the client would print, for the preview and Copy |
| `GET /api/reviews/{id}/blobs/{oid}` | One file version, for expanding context (8.6); only ids that appear in a view of this review |
| `PUT /api/reviews/{id}/viewed` | `{"view", "path", "oid", "viewed"}`: the per-file Viewed checkbox (8.6) |
| `POST /api/reviews/{id}/finish` | `{"decision": "submit" \| "approve" \| "discard"}`; returns the final text for the end screen |

Every path outside `/api/` and the static assets (`/`, `/r/{id}`,
`/login`) returns `index.html`; the SPA routes itself (8.2).

- When the client is disconnected, `stack` and `view` answer from the
  daemon's caches and mark the answer stale, or fail with `503 client
  disconnected` for something never loaded.
- `view` errors: `400` for a malformed view; `404` with a reason when a
  commit no longer exists or isn't a first-parent ancestor. The UI keeps the
  last loaded diff with the "outdated view" banner (UX.md §5.8).
- All strings from the repository are returned as-is (JSON-escaped). The UI
  renders them as text and makes invisible characters visible (7.8); the
  prompt formatter replaces them with `<U+XXXX>` (6.3).

### 4.3 Examples

`GET /api/reviews/r_8k2f/stack`:

```json
{
  "fingerprint": "7f3c…",
  "stack_events": 3,
  "head": "e4f5a6b…",
  "branch": "agent/oauth-refresh",
  "uncommitted": {
    "staged":   { "files": 1, "added": 12, "deleted": 2 },
    "unstaged": { "files": 2, "added": 25, "deleted": 1, "untracked": 1 }
  },
  "commits": [
    {
      "sha": "e4f5a6b…", "short": "e4f5a6b", "parents": ["c3d4e5f…"],
      "subject": "Add token refresh tests", "body": "",
      "author":    { "name": "Claude", "email": "agent@sandbox.invalid", "date": "2026-12-05T09:20:00Z" },
      "committer": { "name": "Claude", "email": "agent@sandbox.invalid", "date": "2026-12-05T09:20:00Z" },
      "signature": { "status": "pending" },
      "stats": { "files": 1, "added": 120, "deleted": 0 }
    }
  ],
  "base": { "sha": "9f8e7d6…", "short": "9f8e7d6", "subject": "…" },
  "more_history": true
}
```

`GET /api/reviews/r_8k2f/view?v=a1b2c3d…-e4f5a6b…`:

```json
{
  "view": { "kind": "commits", "from": "a1b2c3d…", "to": "e4f5a6b…" },
  "label": "a1b2c3d–e4f5a6b (4 commits)",
  "description": "4 commits a1b2c3d–e4f5a6b; uncommitted changes not included",
  "old": { "kind": "commit", "sha": "9f8e7d6…" },
  "new": { "kind": "commit", "sha": "e4f5a6b…" },
  "etag": "\"v1:a1b2c3d…-e4f5a6b…:U3\"",
  "files": [
    {
      "path": "internal/auth/callback.go", "old_path": "internal/auth/callback.go",
      "status": "modified", "kind": "text",
      "old_mode": "100644", "new_mode": "100644",
      "old_oid": "1a2b…", "new_oid": "3c4d…",
      "hunks": [ { "old_start": 40, "old_lines": 3, "new_start": 40, "new_lines": 5, "lines": [ "…" ] } ]
    }
  ]
}
```

## 5. Comments and anchoring

### 5.1 Model

```json
{
  "id": "c_7f3a",
  "view": { "kind": "commits", "from": "823e0c0…", "to": "823e0c0…" },
  "path": "src/callback.go",
  "side": "new",
  "start_line": 7,
  "end_line": 7,
  "version": { "kind": "commit", "sha": "823e0c0…" },
  "oid": "3c4d…",
  "anchor_text": ["\treturn \"tok-\" + code"],
  "line_kinds": "added",
  "body": "Why rename token- to tok-?",
  "created": "2026-12-05T18:59:11Z",
  "updated": "2026-12-05T18:59:11Z"
}
```

- `view`, `path`, `side` and the line range are where the reviewer
  commented. Line numbers count in that side's version of the file.
- `oid` is the blob the lines belong to: the **anchor**. Everything about
  where a comment appears later derives from it.
- `anchor_text` is a copy of the commented lines, for the review panel, for
  outdated comments, and for the prompt (6.3).
- `line_kinds` records what the commented lines were in the view's diff:
  `added`, `removed`, `unchanged`, or `mixed`. The prompt uses it (6.3).
- A comment on unchanged lines is always anchored on the new side, in both
  unified and split layout, so the same comment has one location.
- The overall comment is the single comment with `"view": null` and no
  path.
- Comments are only made on lines of `text` files. File-level comments
  (UX.md §5.5, Could) would be a comment with a path and no lines.

### 5.2 Creating a comment

The UI sends `view`, the view's `etag` as it was displayed, `path`, `side`,
`start_line`, `end_line` and `body`. The daemon:

1. Looks up the cached `ViewDiff` for that ETag; `409 view changed` if it's
   gone or different, so a comment can never anchor to content the reviewer
   didn't see.
2. Checks the lines exist on that side of that file in the shown hunks.
3. Takes `oid` from the file's side, fetches the blob through the source if
   it isn't cached, and **pins** it to the review (persisted with it).
4. Fills `version` and `anchor_text` from the blob.

Editing changes only the body. Comments are editable and deletable until the
review finishes, then read-only.

### 5.3 Where comments are stored

In the daemon, per review, written through to
`$XDG_STATE_HOME/llmvet/reviews/<id>/review.json` with the pinned blobs next
to it. A reloaded tab, a restarted daemon and a disconnected client lose
nothing. Comments are never sent to the client except as the final decision
text.

### 5.4 Line translation

`internal/linemap` maps a line from one blob to another:

- A line diff (Myers, implemented in the package; the module stays free of
  dependencies) between the two blobs. Lines outside changed regions map to
  their new number; lines inside changed regions don't map.
- A range maps when every line in it maps and the mapped lines are still
  contiguous; otherwise it doesn't.
- Identical ids skip the diff. Tables are cached per pair of blob ids, which
  is safe because blobs are immutable.
- Blobs that are binary or above 1 MiB don't translate.

This replaces matching by line content (UX.md §3.3): duplicate lines are
unambiguous because the diff knows which occurrence is which.

### 5.5 Placing comments in a view

`GET /api/reviews/{id}/view/comments?v=…` returns one placement per comment
whose file appears in the view:

```json
[
  { "comment": "c_7f3a", "own": true,  "placement": "inline", "path": "src/callback.go", "side": "new", "start_line": 7, "end_line": 7 },
  { "comment": "c_91bd", "own": false, "placement": "inline", "path": "src/callback.go", "side": "old", "start_line": 12, "end_line": 12 },
  { "comment": "c_0c2e", "own": false, "placement": "file",   "path": "src/token.go", "reason": "changed", "line": 57 },
  { "comment": "c_55aa", "own": false, "placement": "file",   "path": "src/token.go", "reason": "outside_hunks", "line": 140 }
]
```

For each comment, against the view's current diff:

1. **Find the file**: the comment's path on either side of the view, or a
   rename in the view whose old path is the comment's path. No match: no
   placement (the comment is still in the review panel).
2. **Translate**: first to the side the comment was made on, then to the
   other side, from the comment's `oid` to that side's blob id.
3. **Place**:
   - mapped and inside a shown hunk: `inline` on that side; a comment on a
     new line that maps only to the old side lands on the removed line
     (UX.md §3.3);
   - mapped but outside the shown hunks: `file`, reason `outside_hunks`,
     with the line number;
   - not mapped on either side: `file`, reason `changed`.
4. `own` is true when the view is the comment's own view.

The daemon computes placements because it holds the blobs and the
translation tables; the UI only renders them. A view's placements are cached
by the view's ETag and the comment set.

### 5.6 Outdated comments

A comment is **outdated** when its own view no longer shows it:

- its view no longer exists (a commit was rewritten away, so the view
  returns `404`), or
- its own view's current diff doesn't place it inline: the file left the
  view, or the commented lines changed. Only views on the index or working
  tree can change like this; commits views are immutable.

An outdated comment keeps its original view, location, `anchor_text` and
pinned blob. It stays editable, is listed in the review panel under its
view with an "outdated" marker, and is included in the prompt with its
original label. When its own view comes back unchanged (an amend reverted,
a layer refilled with the same content), it stops being outdated.

### 5.7 Limits and edge cases

- Comments only on `text` files. Symlinks are text for this purpose (their
  content is the target path).
- A file renamed between two versions outside the shown view isn't followed;
  the comment doesn't appear inline there.
- A comment on a disconnected review can still be created on any view whose
  diff and blobs are cached; otherwise the UI shows the view as unavailable.
- Review rounds (VISION.md §5) fit this model: a later round is new views on
  new versions, and earlier comments place into them by the same
  translation.

## 6. Output

### 6.1 Outcomes and exit codes

| Outcome | stdout | Exit | Exit with `--exit-code` |
|---|---|---|---|
| Approve, no comments | nothing | 0 | 0 |
| Approve with notes | approval text (6.3) | 0 | 0 |
| Submit | review prompt (6.3) | 0 | 1 |
| Discard in the UI, or Ctrl-C | nothing | 130 | 130 |
| Error: usage, Git, service unreachable, protocol, unknown review | nothing; message on stderr | 1 | 2 |

- Submit needs at least one comment (the overall comment counts). The UI
  disables it otherwise; `finish` answers `400`.
- Without `--exit-code`, Submit and Approve with notes both exit 0 with
  text on stdout; only the first line tells them apart (UX.md §6). Scripts
  and harnesses should use `--exit-code` or `--json`.
- **Compatibility:** `share/llmvet-core.ts` treats any non-empty stdout as
  "comments to address", so it reads approve-with-notes as changes
  requested. Harness integrations aren't a constraint (UX.md §13); they
  move to `--json` in the integrations phase.
- **Service unreachable** (decided): the client fails, with no fallback to
  an in-process server. The message names the address and where it came
  from, and how to start the service:

  ```text
  llmvet: no llmvet service at unix:/run/user/1000/llmvet/client.sock (default): connection refused
  Start it with:   systemctl --user enable --now llmvet.socket
  Or in a shell:   llmvet serve
  From a container, mount the service's sandbox socket and set LLMVET_SERVER.
  ```

  llmvet ships `llmvet.socket` and `llmvet.service` systemd user units. The
  socket unit owns the UI port and the `host` socket and starts the daemon
  on the first connection; the daemon takes the listeners from systemd
  (`LISTEN_FDS`) and creates any further sockets from its config itself.

### 6.2 stderr

- Right after registering: `llmvet: review r_8k2f open at http://127.0.0.1:7417/r/r_8k2f`.
- If the connection to the service drops: `llmvet: lost connection to the
  service, retrying` once, then retries every 2 seconds for up to 10
  minutes before failing. Reviews and hashed client keys are persisted, so
  after a daemon restart the same review continues.
- Errors as in 6.1. stderr never carries repository content.

### 6.3 Prompt text

The daemon builds the text (`internal/prompt`, replacing
`internal/server/prompt.go`). The same text is shown in the preview, copied
by Copy, sent to the client as the decision, and returned by MCP's
`wait_for_review`.

```text
The reviewer left the following comments on your changes. Address each one, then re-run the review.

Review of main.. on branch agent/oauth-refresh (HEAD e4f5a6b, base 9f8e7d6).

Overall:
> Good direction. Please squash the two test commits.

Unstaged: web/src/App.tsx:7 (removed line)
    import { reportWebVitals } from './vitals';
> Keep this import, it's used in production builds.

Staged: docs/notes.md:3 (added line)
    TODO: remove before merge
> Drop this before committing.

Commits a1b2c3d^..e4f5a6b (4 commits): internal/auth/token.go:10-14 (added lines)
    func refresh(tok *Token) error {
        if tok == nil {
            return errNilToken
        }
    … (1 more line)
> This block duplicates the helper in util.go.

Commit a1b2c3d (Add OAuth callback handler): internal/auth/callback.go:42 (added line, outdated: these lines changed since the comment)
    if tok.Expiry.Before(now) {
> Why not reuse validateToken()?
```

- **First line**: Submit: "The reviewer left the following comments on your
  changes. Address each one, then re-run the review." Approve with notes:
  "The reviewer approved your changes and left the following notes. No
  changes are required." Nothing else is added: no tool instructions, no
  hints that depend on the agent (PRIOR-ART.md).
- **Scope line**: what was reviewed and the HEAD the comments refer to, so an
  agent that has moved on since can tell. With no range: `Review of
  uncommitted changes on branch … (HEAD …)`.
- **Order**: overall comment, then views in stack order (Unstaged, Staged,
  Uncommitted, then commit views by their newest commit, newest first;
  a wider run before a narrower one with the same newest commit), then by
  path and line within a view.
- **Labels**:

  | View | Label |
  |---|---|
  | One commit | `Commit a1b2c3d (<subject>)` |
  | Run of commits | `Commits a1b2c3d^..e4f5a6b (4 commits)` |
  | Run starting at a root commit | `Commits from root commit a1b2c3d through e4f5a6b (4 commits)` |
  | Staged / unstaged / both | `Staged`, `Unstaged`, `Uncommitted` |

  Short SHAs are Git's own abbreviation (`%h`), unique in the repository.
- **Location**: `path:line` or `path:start-end`, numbered in the side the
  comment was made on, with the old path for removed lines of a renamed
  file. The parenthesis comes from `line_kinds` (5.1): `added line(s)`,
  `removed line(s)`, `unchanged line(s)`, `changed lines` for mixed; plus
  `outdated: …` for outdated comments (5.6).
- **Code**: the commented lines from `anchor_text`, indented four spaces;
  more than five lines show the first four and `… (N more lines)`.
- **Body**: the reviewer's text, each line prefixed `> `, CRLF normalised to
  LF, otherwise as typed.

**Sanitising** agent-controlled strings (subjects, paths, branch and scope
expressions, anchor text) for stdout and the agent:

- Paths that contain control characters, `"`, `\`, or invalid UTF-8 are
  printed in Git's C-quoted form, so the agent can pass them to Git as-is.
  Other non-ASCII UTF-8 is kept.
- In every other string, C0 controls except tab, DEL, C1 controls, bidi
  controls (U+061C, U+200E–U+200F, U+202A–U+202E, U+2066–U+2069) and
  zero-width characters (U+200B–U+200D, U+2060, U+FEFF) become a visible
  `<U+202E>`. ESC becomes `<U+001B>` too, which also defuses escape
  sequences. Invalid UTF-8 becomes U+FFFD.
- Subjects are truncated to 80 characters with `…`.
- One function implements this, and the UI's visible-invisibles rendering
  (7.8) uses the same character set.

### 6.4 `--json`

One JSON object on stdout for every decision, including discard. Errors
print nothing on stdout. Exit codes are as in 6.1.

```json
{
  "decision": "submit",
  "review_id": "r_8k2f",
  "url": "http://127.0.0.1:7417/r/r_8k2f",
  "scope": { "requested": "main..", "base": "9f8e7d6…", "head": "e4f5a6b…", "branch": "agent/oauth-refresh" },
  "text": "The reviewer left the following comments …",
  "overall": "Good direction. Please squash the two test commits.",
  "comments": [
    {
      "view": "a1b2c3d…-e4f5a6b…",
      "view_label": "Commits a1b2c3d^..e4f5a6b (4 commits)",
      "path": "internal/auth/token.go",
      "side": "new",
      "start_line": 10,
      "end_line": 14,
      "line_kinds": "added",
      "anchor_text": ["func refresh(tok *Token) error {", "…"],
      "outdated": false,
      "body": "This block duplicates the helper in util.go."
    }
  ]
}
```

- `decision` is `submit`, `approve` or `discard`; consumers decide on it,
  never on `text`.
- Strings are unsanitised (JSON escaping makes them safe to parse); only
  `text` is the sanitised prompt. A path that isn't valid UTF-8 is given in
  C-quoted form with `"path_quoted": true`.

## 7. Hardening

### 7.1 Threat model

| Party | Trusted? | Notes |
|---|---|---|
| Reviewer, browser, daemon, host config | Yes | |
| Repository's `.git` and Git config | Yes, as Git trusts them | The escrow guarantees this (handoff); an agent that can write `.git/config` where the client runs can already run code there |
| Repository content: messages, identities, paths, file contents, symlinks, `.gitattributes` | **No** | Treat like a pull request from a stranger |
| A client with an untrusted credential | **No** | It can send anything (1.4) |
| Other web pages in the reviewer's browser | **No** | Cross-site requests, DNS rebinding |

### 7.2 Client: running Git

- `exec` with an argument list, never a shell; `--end-of-options` before
  revisions. Revisions from the command line are resolved once to full SHAs
  (2.1); everything after that passes SHAs only.
- SHAs and blob ids from the daemon must be lowercase hex of the
  repository's hash length, and are checked with
  `git rev-parse --verify --end-of-options <sha>^{commit}` (SHAs) or by
  looking the id up in `git cat-file --batch`, which reports a missing id
  without failing (blobs), before use.
- Output format is pinned against user config: `--no-color --no-ext-diff
  --no-textconv --text --src-prefix=a/ --dst-prefix=b/ --no-relative
  --submodule=short --full-index --abbrev=<hash length>` (raw entries carry
  abbreviated ids by default), and `-c core.quotePath=true
  -c log.showSignature=false`.
- Environment: `GIT_OPTIONAL_LOCKS=0`, `GIT_TERMINAL_PROMPT=0`,
  `GIT_PAGER=cat`.
- Every command has a 30-second timeout and an output cap; exceeding the cap
  makes the file or view `too_large` instead of exhausting memory. The cap
  is enforced while reading: at most one byte past it is read, and nothing
  is returned above it. At most four Git commands run at once.
- Git runs in a process group of its own, and a command ended by the
  timeout, the caller's cancellation or an early return takes the whole
  group with it: a clean or smudge filter or an alias's child never
  outlives it. A reader that stops before the end of a command's output
  ends the command at once rather than waiting for the timeout, whether or
  not Git has exited by then; the reader's result stands and Git's exit
  status is not consulted. A command's pipes are closed once Stream is
  done with them, whichever way the command ended.
- External diff drivers and textconv never run. Clean/smudge filters come
  from Git config (trusted) and run as they do for `git diff`.

### 7.3 Client: parsing

- File metadata (status, modes, blob ids, paths) comes from `git diff --raw
  -z`, where paths are NUL-terminated and need no unquoting. The patch text
  comes from the same invocation, `git diff --patch-with-raw -z`, so both
  describe one state. **Verified in phase 1: one invocation is practical to
  split.** Git prints every raw entry first (a rename or copy holds two
  paths), then an empty record as the separator, then the patches in the
  same order. The raw section is read record by record rather than found by
  searching for the separator, because the patch of a binary file can
  contain NUL bytes. Each patch ends where the next `diff --git ` line
  starts, which no hunk line can begin with. Entries and patches are paired
  by position; a count mismatch, or a patch that doesn't describe its entry,
  fails the view.
- A path with unresolved conflict markers has no patch (2.4). Against the
  index or a commit its `U` entry is followed by `* Unmerged path <path>`,
  matched in full against the entry's path: a name can hold a line shaped
  like another note, so the next such line can't be taken as its end. A
  combined `::` entry, against the working tree, names the "ours" and
  "theirs" stages and the working-tree mode, and nothing follows it. The
  kind of entry decides which is expected; a missing note, or a note for
  another path, fails the view. Either becomes a file with status
  `unmerged`.
- `Parse` decodes C-quoted paths in `diff --git`, `---`/`+++` and
  `rename`/`copy` lines. Git quotes each name separately, prefix included
  (`"a/x\tb"`), and follows a plain name that contains spaces with a tab in
  `---`/`+++` lines. A header line is accepted only when the name it holds
  equals the raw entry's path, so a hostile file name can never be shown
  under another file's name, and paths containing ` b/` need no split.
- Commit fields: NUL-separated, fixed field count (2.2).
- Content that isn't valid UTF-8 is sent with invalid bytes replaced by
  U+FFFD and the file marked `lossy`. Blobs travel base64-encoded, so ids
  stay exact.

### 7.4 Client: binary files and attributes

- Every diff uses `--text`, so `.gitattributes` can't turn a text diff into
  "Binary files differ". The client decides binary-ness with Git's own
  heuristic: a NUL byte in the first 8000 bytes of either side. Binary
  files are sent without hunks.
- A view or a stack whose changes touch any `.gitattributes` file carries a
  `gitattributes_changed` warning; the UI shows it in the header (UX.md
  §5.1).
- When Git converts working-tree content for the diff (`core.autocrlf`, or
  `text`, `eol`, `filter` or `working-tree-encoding` attributes on the
  path, via `git check-attr`), the raw file differs from what the diff
  shows. Such a working-tree side is marked `converted` and gets no blob
  id: comments on it work in their own view, with `anchor_text` taken from
  the diff lines, but don't translate to other views.

### 7.5 Client: working-tree access

- Every working-tree read goes through one `os.Root` opened at the top
  level. It refuses `..`, absolute paths and symlinked parent directories.
  The module targets Go 1.26, so `Root.Lstat`, `Root.Readlink` and
  `Root.OpenFile` are all available.
- For each path, `Lstat` first:
  - **symlink**: `Readlink`; the content is the target path, in the same
    shape Git uses for a committed symlink. The target is never opened,
    whether it points inside or outside the repository.
  - **regular file**: `OpenFile(O_RDONLY|O_NOFOLLOW|O_NONBLOCK)`, then the
    open file's `Stat` must still be a regular file and `os.SameFile` as
    the `Lstat` result. This closes the race where the agent swaps in a FIFO
    or a symlink between the two calls. At most 1 MiB of content is kept;
    an untracked file larger than that is `too_large` with its size.
  - **directory** (an untracked nested repository): listed with kind
    `nested`, not shown.
  - **anything else** (FIFO, socket, device): `special`, never opened. Git
    doesn't offer such files among untracked files and can't track them, so
    this arises only when a file changes type between `Lstat` and the open.
- Untracked paths come from `git ls-files --others --exclude-standard -z`.
- Commit and index content always comes from Git objects
  (`git cat-file --batch`), never from disk.
- **No request from the daemon carries a path.** Requests carry view
  strings, SHAs and blob ids. The client maps a working-tree blob id back
  to a file only through its own most recent diff, so not even a
  compromised daemon can make it read an arbitrary file.

### 7.6 Daemon: input from clients

- Request bodies are size-limited (`http.MaxBytesReader`: 64 KiB for
  register, 32 MiB for poll), decoded strictly, and validated: SHAs and ids
  are hex of the right length, views parse, enums are known, hunk line
  counts match their lines, line numbers increase. A malformed diff becomes
  a view error, never a partial render.
- Caps: path 4 KiB, subject 1 KiB, body 64 KiB, host label 64 characters,
  20 000 files per view; anything over is truncated and marked.
- Blobs are rehashed on arrival; a mismatch is rejected and logged.
- Quotas per credential: 20 open reviews, 256 MiB of cached and pinned data
  per review. Unpinned caches are evicted least-recently-used.
- Review, comment and client-key ids are generated by the daemon (128-bit
  random). Storage paths are built only from those ids. Nothing a client
  sends ever names a file, a program or a URL on the host.
- A request to a client times out after 60 seconds; the UI gets `504`.

### 7.7 Daemon: UI listener

- Authentication and `Host`/`Origin` checks as in 4.1. No `GET` changes
  state (`GET /api/approve` is gone since 0.4.x).
- Response headers: `Content-Security-Policy: default-src 'none';
  script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:;
  font-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'self';
  frame-ancestors 'none'`, `X-Content-Type-Options: nosniff`,
  `Referrer-Policy: no-referrer`, and `Cache-Control: no-store` on the API.
  (`'unsafe-inline'` for styles only because `react-diff-view` sets inline
  styles; to be checked.)
- The UI binds to loopback. Binding elsewhere needs an explicit flag and
  prints a warning, since the cookie would travel over plain HTTP.

### 7.8 UI rendering

- Repository content and comment bodies are React text nodes only: no
  `dangerouslySetInnerHTML`, no Markdown or HTML rendering, no linkifying.
  Syntax highlighting (`refractor`) produces element trees rendered as
  React elements, never HTML strings.
- **Visible invisibles**: the characters from 6.3 are shown as small badges
  (`U+202E`) in code, paths, subjects and names. A line with a bidi control
  gets a warning marker in the gutter, and its file a warning in the file
  list.
- Long values truncate with CSS; the full value is available as plain text
  (tooltip or details), never by expanding markup.

### 7.9 Acceptance tests

`GitSource` tests run against real temporary repositories; daemon tests use
a fake `Source` and a fake client speaking the protocol.

| Input | Where | Expected |
|---|---|---|
| Committed symlink to a file outside the repo | `GitSource` | Kind `symlink`, content is the target path; the target's content appears in no `Source` output |
| Untracked symlink to a file outside the repo | `GitSource` | Same |
| Untracked symlink to a directory | `GitSource` | Listed as a symlink, not descended |
| FIFO in the working tree | `GitSource` | Not listed: Git offers no FIFO among untracked files. `Diff` returns promptly |
| Unresolved merge conflict | `GitSource`, `diff.Parse` | Status `unmerged` in the staged view without hunks; the working-tree file with its markers against the "ours" stage in the unstaged view; the uncommitted view shows Git's own diff |
| Submodule entry whose commit exists in the parent repository | `GitSource` | Kind `submodule`; `cat-file` is told it names a commit and skips it; `Blobs` leaves it out |
| Clean or smudge filter that never finishes | `git.Runner` | The timeout ends Git and the filter's processes |
| SSH-signed commit, unsigned commit, key missing from `allowedSignersFile` | `GitSource` | `good`, `none`, `untrusted`; skipped with a message when `ssh-keygen` is missing |
| FIFO opened through the regular-file path | Unit test of the open helper | Rejected without blocking |
| `.gitattributes` marking a text file `binary` | `GitSource` | Text diff shown, `gitattributes_changed` warning |
| Files named with a tab, `"`, `\`, and a directory `x b` containing `y.txt` | `GitSource`, `prompt` | Correct paths and hunks; C-quoted in the prompt |
| Bidi override in code | `prompt`; UI by hand | `<U+202E>` in the prompt; badge and gutter marker in the UI |
| ANSI escape and BEL in a commit subject | `prompt`, client stdout | `<U+001B>`, `<U+0007>`; no raw control bytes on stdout |
| Client sends a blob whose content doesn't match its id | Daemon | Rejected |
| Client sends oversized or malformed data | Daemon | Rejected or marked truncated; the daemon keeps serving |
| Comment create with a path or line not in the shown view | Daemon | `400` |
| UI request without the session cookie | Daemon | `401` |
| UI request with the wrong `Origin` or `Host` | Daemon | `403` |
| Reattach with another credential | Daemon | `404` |
| Service not running | Client | Message from 6.1; exit 1, or 2 with `--exit-code` |
| `--exit-code` outcomes | Client against a fake daemon | 0 / 0 / 1 / 130 / 2 per 6.1 |

## 8. UI

### 8.1 Design workflow with Open Design

Open Design produces the visual design; the shipped UI is hand-written
React against the API above. Prototype code is reference, never copied: it
is single-file HTML with vendored React and Babel, built for previews.

```mermaid
flowchart LR
  Brief["UX.md §1–12<br/>+ sample data"] --> OD["Open Design<br/>linear-app, §8.1 adjustments"]
  OD --> Proto["Prototypes per deliverable<br/>open-design/*.html"]
  OD --> Tokens["Token sheet<br/>colour, type, spacing, radii"]
  Tokens --> CSS["web/src/theme/tokens.css<br/>from open-design/tokens.css"]
  Proto --> React["React components"]
  CSS --> React
  React --> Demo["llmvet serve --demo<br/>same sample data"]
  Demo -- "screenshots, both themes" --> Proto
```

1. **Brief**: UX.md §1–12 including the sample data (§12), with `linear-app`
   and the §8.1 adjustments.
2. **Output kept in the repository**: the prototypes and the token sheet
   in `open-design/`; `index.html` links every screen. Review screens have
   a theme toggle in their header, and the component sheets show both
   themes side by side, so no PNGs are kept. `open-design/review-data.js`
   is the canonical sample data. These are the reference for
   implementation and later review.
3. **Tokens first**: `open-design/tokens.css` becomes
   `web/src/theme/tokens.css`, one block per theme, following
   `prefers-color-scheme` unless `data-theme` is set. The dark theme uses
   hex values and the light theme `oklch()`, so Tailwind 3's
   `<alpha-value>` channel pattern doesn't apply: `tailwind.config.js` maps
   colours to plain `var(--bg)`, `var(--accent)` and so on, and
   translucent fills use the explicit tint tokens the design defines
   (e.g. `--accent-tint`) instead of opacity modifiers. Type scale,
   spacing, radii and layout sizes map the same way. Components use
   Tailwind utilities and never raw colours. Today's hard-coded `slate`,
   `blue`, `green` and `red` classes and the CSS in `index.css` are
   replaced.
4. **Components** are written against the prototypes. `open-design/review.css`
   and the prototype scripts are reference, not code to copy.
5. **Comparison**: `llmvet serve --demo` (8.10) serves the same sample data,
   so the implemented UI and the prototypes can be compared screen by
   screen, in both themes.

Fonts: the system sans and monospace stacks (UX.md §8.1). Embedding Inter
is possible later; it isn't needed to match the design's density.

### 8.2 Technology and structure

- Kept: React 18, TypeScript, Vite, Tailwind CSS 3, `react-diff-view` 3,
  `refractor`. The bundle is still embedded with `//go:embed`.
- **No new runtime dependencies.** Routing is two paths, server state is a
  handful of fetches with polling, and selection is a pure function; a
  router, a query library or a state library would cost more than they
  save.
- **Added dev dependency: Vitest**, for the pure modules only (8.9).
- **Routing**: `/` the review list, `/r/{id}` a review, `/login` the login
  page; `history.pushState` and a `popstate` listener in one small module.
  View state lives in the query string of `/r/{id}`:

  | Parameter | Meaning | Default |
  |---|---|---|
  | `v` | View string (2.3) | With a range: all commits in the range, or Uncommitted when the range has no commits. Without a range: Uncommitted, or the newest commit when there are no uncommitted changes |
  | `file` | File to scroll to | first file |
  | `layout` | `unified` or `split` | `unified` |
  | `ws` | `ignore` to ignore whitespace | off |
  | `c` | Comment to scroll to | none |

  Changing the view pushes a history entry, so back/forward walk through
  views; scrolling to a file or comment replaces the current entry.
- **Preferences** that aren't review data stay in `localStorage`: theme,
  left column width, file list tree/flat, "show other-view comments".

```text
web/src/
  main.tsx, App.tsx          router: ReviewList | ReviewPage | Login
  api/client.ts              typed fetch wrappers, error classes (401, 404, 409, 503)
  api/types.ts               TypeScript mirrors of the JSON in 4.3 and 5.1
  state/route.ts             path and query string, push/replace
  state/review.tsx           ReviewProvider: polling, stack, comments, placements
  state/selection.ts         stack selection rules (pure)
  state/shortcuts.ts         shortcut registry; the overlay is generated from it
  lib/invisibles.ts          invisible-character detection and splitting (pure)
  lib/diff.ts                today's transform.ts: hunk mapping, language, tokens
  theme/tokens.css
  pages/ReviewList.tsx, ReviewPage.tsx, Login.tsx, EndState.tsx
  components/
    header/    Header, SourceBadge, LiveStatus, Warnings
    stack/     StackPanel, StackRow, StackMarker
    files/     FileTree
    view/      ViewBar, CommitDetails, CommitList
    diff/      DiffList, FileDiff, FileHeader, SpecialFile, CommentRail
    comments/  InlineComment, OtherViewComment, FileHeaderComments, Composer
    review/    ReviewDrawer, PromptPreview, FinishButtons
    common/    SafeText, Banner, CopyButton, ShortcutOverlay
```

Removed: `DiffViewer.tsx`, `DiffHeader.tsx`, `FileList.tsx`,
`useDiff.ts`, `useQueryParams.ts` and the old `api.ts`. Their behaviour
moves into the components above; nothing is kept alongside.

### 8.3 Data flow

```mermaid
sequenceDiagram
  participant UI as ReviewProvider
  participant D as Daemon
  loop every 2 s
    UI->>D: GET /api/reviews/{id}
    D-->>UI: state, liveness, fingerprint, comments_version
  end
  opt fingerprint changed
    UI->>D: GET /stack
    UI->>D: GET /view?v=… (If-None-Match)
    D-->>UI: 304, or 200 with a new ETag → "This view changed" banner
  end
  opt comments_version changed, or the view was replaced
    UI->>D: GET /comments and GET /view/comments?v=…
  end
```

- `ReviewProvider` holds the review summary, stack, comments, the
  displayed `ViewDiff` and its placements, and exposes them through
  context. Components never fetch on their own, except the drawer's prompt
  preview and blob expansion.
- **The displayed diff never changes by itself** (UX.md §5.8). A newer
  diff for the same view is held as "pending"; the banner's Reload swaps it
  in and restores the scroll position on the same file and nearest line.
  The stack updates in place: new commits marked new, vanished commits
  removed, and a selection that no longer exists keeps showing its last
  diff with the "outdated view" banner.
- **Comment changes** go to the server and the provider refetches; the
  daemon is local, so there's no optimistic update to get wrong. A `409
  view changed` on create keeps the composer open with "This view changed
  since you loaded it. Reload to comment" and the typed text intact.
- `comments_version` makes a second tab on the same review stay in sync.
- **Client states** from the summary: disconnected → banner; views that
  answer `503` show "Not available while the client is disconnected";
  stale cached answers are marked. The daemon unreachable (fetch fails) →
  banner, everything on screen kept, polling continues with backoff.
- Finished or discarded reviews render `EndState` read-only, from the
  summary, so a reload after finishing still shows the result and Copy.

### 8.4 Layout

A CSS grid: header row; left column (stack above file tree); main column
(view bar, then the diff); the review drawer on the right, pushing the diff
on screens 1600 px and wider, overlaying it below that.

- Header and view bar are sticky; file headers stick below the view bar.
- The left column's width is draggable (240–480 px, persisted) and
  collapsible; `f` toggles focus mode, hiding the left column and the
  drawer.
- The stack takes the space it needs up to 45% of the column and scrolls
  inside; the file tree takes the rest.
- 1280×720 works with the left column at its minimum; at 2560 the diff area
  grows, code lines don't stretch beyond the content.

### 8.5 Stack and selection

`state/selection.ts` is a pure module: rows in, selection and view string
out. It encodes UX.md §3.2 once, for mouse, keyboard and tests.

```ts
type Row =
  | { kind: "unstaged" | "staged"; group: "uncommitted"; empty: boolean }
  | { kind: "commit"; group: "commits"; sha: string; inScope: boolean };

type Selection = { anchor: number; focus: number } | null; // indices into rows

function click(rows: Row[], sel: Selection, i: number): Selection;
function shiftClick(rows: Row[], sel: Selection, i: number): Selection; // other group → new selection at i
function moveFocus(rows: Row[], sel: Selection, delta: 1 | -1, extend: boolean): Selection;
function toView(rows: Row[], sel: Selection): string; // "staged", "uncommitted", "<from>-<to>", …
function fromView(rows: Row[], view: string): Selection | "not_in_stack";
```

- Empty layers can't be selected. Selecting both uncommitted layers gives
  `uncommitted`; "All commits" selects the whole in-scope run.
- Out-of-scope history rows (UX.md §3.5) are selectable one at a time or
  as runs, like in-scope commits, and render greyed.
- `fromView` maps a URL's view back to rows on load. A view whose commits
  aren't in the stack (history not loaded yet, or rewritten away) loads
  history pages until found, up to a limit, then shows the view's diff
  with no stack highlight.
- ARIA: the stack is a `listbox` with `aria-multiselectable`, rows are
  `option`s with `aria-selected`; HEAD and base markers are separators.
  Arrow keys move, Shift+arrows extend, Enter applies, matching UX.md §5.2.
  The range band is a continuous background behind the selected rows, with
  a left edge bar so it doesn't rely on colour.

### 8.6 Diff area

- **Rendering**: `react-diff-view`'s `Diff` per file, as today, with
  `tokens` from `refractor` and `markEdits` for word-level highlights. Its
  `widgets` prop places comments and the composer under change keys, as
  `FileDiff.tsx` does today.
- **Large reviews** (UX.md §5.5): every file starts as a header plus a
  placeholder of estimated height. An `IntersectionObserver` renders a file
  (and tokenizes it) when it comes within two screens of the viewport, so a
  60-file view costs only what's on screen. Files over 1000 changed lines,
  lockfiles and generated files start collapsed with "Load diff".
- **Special files** get `SpecialFile` instead of hunks: binary (size),
  symlink (`→ target`, old → new when changed), submodule (old → new
  commit), mode change only, special file, too large (size), converted
  (7.4: commentable in this view only), lossy UTF-8 (a notice above the
  diff).
- **Context expansion** between and around hunks loads the side's blob
  (`GET …/blobs/{oid}`) and uses `expandFromRawCode`. Not available for
  sides without an id (converted files) or while the client is
  disconnected and the blob isn't cached.
- **Gutter**: hover shows "+" for commenting; click opens the composer
  under that line; shift-click or drag selects a range (`selectedChanges`)
  and opens it under the range's last line. Both sides in split layout;
  unchanged lines always anchor to the new side (5.1). Keyboard: `c` on the
  focused line, with focus moved by `n`/`p` between hunks and arrow keys
  within.
- **Comments**: `InlineComment` for the view's own comments (accent edge,
  edit and delete). `OtherViewComment` for placements from other views:
  muted, a chip with the view's short label, collapsed to one line, "Go to
  view". `FileHeaderComments` lists the `file` placements with their reason
  ("line changed since", "line 140, outside the shown changes"). A toggle in
  the view bar hides other-view comments.
- **Viewed**: per file, per view, keyed by the file's new-side blob id, so
  a file that changes after being marked viewed is unviewed again
  (GitHub's behaviour). Stored by the daemon (`PUT …/viewed`); viewed files
  collapse; the file tree shows `7/12 viewed`.
- **Comment rail**: a thin strip along the diff's right edge marks file
  boundaries and comment positions, clickable, so comments are findable
  when scrolling fast (UX.md §8).

### 8.7 Review drawer, finishing and the review list

- **Drawer**: comments grouped by view in stack order, then file and line,
  outdated ones marked; the overall comment; the prompt preview; Copy; the
  finish buttons.
- **Prompt preview** comes from `GET …/prompt?decision=…`, refetched
  (debounced 300 ms) when comments change. Both framings are fetched, so
  hovering or focusing Approve switches the preview instantly.
- **Copy** uses `navigator.clipboard.writeText`. `127.0.0.1` and
  `localhost` are secure contexts, so the API is available; on a
  non-loopback bind it falls back to selecting the text in a read-only
  textarea. Copying doesn't finish the review.
- **Finish buttons**: "Submit review" (primary with comments, disabled
  with none), "Approve" or "Approve with N notes", and "Discard review"
  behind a confirmation, styled as a quiet destructive action. Approving
  never asks for confirmation (UX.md §5.6).
- **End state** (UX.md §5.7): what happened, whether the client has
  received it ("Delivered to the agent" once the client acknowledged the
  decision, else "Waiting for the agent's llmvet to collect it"), the
  prompt with Copy, and the comments read-only.
- **Review list** (UX.md §5.10): a dense table, open reviews first, newest
  first; credential name and trust as a badge; a new review appears on
  the next poll of `GET /api/reviews` (every 5 s while the list is open)
  and is highlighted. The tab title shows the number of open reviews.

### 8.8 Untrusted text, keyboard and accessibility

- **`SafeText`** renders every repository string outside the diff
  (subjects, bodies, names, paths, branch, scope): plain text, invisible
  characters from `lib/invisibles.ts` replaced by badges, truncation by
  CSS with the full value in a `title`. Paths render the directory dimmed
  and the file name emphasised.
- **In the diff**, invisible characters are split into their own tokens
  with a `tokenize` enhancer and drawn as badges by `renderToken`; lines
  with a bidi control get a gutter marker, and their file a warning in the
  tree (7.8).
- **Shortcuts** (UX.md §7) are registered in `state/shortcuts.ts` with
  their key, description and handler; one `keydown` listener dispatches
  them and ignores events from text fields; `?` shows the overlay generated
  from the same registry, so it can't drift from the behaviour.
- **Focus**: opening the drawer moves focus into it and `Esc` returns it;
  the composer autofocuses and returns focus to its line on save or cancel.
  The file tree is a `tree` with `treeitem`s. Status (added, deleted,
  signature, outdated, viewed) always has a text or icon, not just colour.

### 8.9 Checks

- `tsc -b` (part of `npm run build`) stays the static check.
- **Vitest** for the pure modules, where the rules live:
  - `selection.ts`: click, shift-click across the HEAD line starts a new
    selection, empty layers unselectable, keyboard extension, view strings
    round-trip through `toView`/`fromView`.
  - `invisibles.ts`: every character class from 6.3 detected; splitting
    keeps the text otherwise intact.
  - `route.ts`: query parameters parse and serialise, defaults omitted.
- Components are checked against the prototypes on `--demo` (8.10) in a
  browser, both themes; no component snapshot tests.
- `just test` runs `go test ./...` and the Vitest suite.

### 8.10 Demo and development

- **`llmvet serve --demo`** starts the daemon with one extra in-memory
  review backed by a fake `Source` holding the sample data from
  `open-design/review-data.js` (UX.md §12 plus the additions made during
  design): four commits (one unsigned), staged, unstaged and untracked
  changes including a symlink and a binary file, plus a hostile-names file
  and a bidi line for 7.8. The demo review is never persisted. It's the
  shared fixture for design comparison, screenshots and frontend
  development without a repository.
- **Development**: `npm run dev` with Vite's proxy forwarding `/api` to the
  daemon. The daemon accepts the Vite origin only when started with
  `--dev-origin http://localhost:5173`, a flag that warns on start.

## 9. Phasing

### 9.1 Principles

- **Every phase ends releasable**: `just check` passes, the harness flow
  (agent runs `llmvet`, reads stdout) works, and the README matches the
  behaviour.
- **Reviewing commits arrives early** (phase 2), with a plain UI, rather
  than waiting for the redesign.
- **Interim code has an end date**: anything written only to bridge
  phases is named below with the phase that deletes it.
- **Docs move with the code**: README, AGENTS.md (packages, build, test)
  and the agent skill are updated in the phase that changes what they
  describe.
- Tests follow the handoff: Git behaviour against real temporary
  repositories, never mocked Git output; the daemon against a fake
  `Source` and a fake client.

```mermaid
flowchart LR
  P0["0 · Design<br/>Open Design prototypes, tokens"]
  P1["1 · Repository model<br/>and hardening"]
  P2["2 · Service and client<br/>commits reviewable"]
  P3["3 · New UI"]
  P4["4 · Comments across views"]
  P5["5 · Integrations<br/>and packaging polish"]
  P1 --> P2 --> P3 --> P4
  P0 --> P3
  P2 --> P5
```

Phase 0 runs in parallel with 1 and 2; it depends only on UX.md. Phase 5
can start once phase 2's output contract (6.1–6.4) is stable.

### 9.2 Phase 0: design

- Open Design prototypes for UX.md §12 deliverables 1–12, the extra states
  and the token sheet, in `open-design/` (8.1).
- **Done when**: every deliverable exists in both themes, and the tokens
  meet WCAG AA for text and diff backgrounds (UX.md §9).
- **Status: done** (commit `d29f715`). Every review screen has a theme
  toggle, and the sheets show both themes. The token sheet's 68 computed
  pairs all pass, except `--meta` at 3.45:1 (dark) and 3.11:1 (light), which
  is used only for separators, disabled controls and dashed markers, where
  3:1 applies.

### 9.3 Phase 1: repository model and hardening (release 0.4.x)

The model from section 2 and the client-side hardening from section 7,
used by today's one-shot server, so the hostile-repository fixes ship before
the architecture changes.

- `internal/git`: command runner with pinned flags, environment, timeouts,
  output caps, NUL-separated parsing (7.2).
- `internal/diff`: `--raw -z` pairing, C-quoted paths, modes, blob ids,
  `kind`, `size`, `untracked` (2.4, 7.3). Verify `--patch-with-raw -z`
  here.
- `internal/review`: `Scope`, `Stack`, `View`, `ViewDiff`, `Source`,
  `GitSource` with history, lazy signatures, blobs and working-tree ids
  (2.1–2.6); working-tree access through `os.Root` (7.5); binary decision
  and `.gitattributes` warning (7.4).
- Today's server swaps `DiffFn` for `Source`; `GET /api/diff?staged=` maps
  to the `staged` and `unstaged` views. **Interim, deleted in phase 2.**
- Two fixes to today's server: `GET /api/approve` removed, and `Host` and
  `Origin` checked on every request (0).
- **Acceptance**: the `GitSource` rows of 7.9; commits, root commits,
  merges (first parent), staged, unstaged and untracked views against
  temporary repositories; signatures good, unsigned and unknown key (SSH
  signing with a temporary `allowedSignersFile`); a cross-origin `POST`
  rejected; the harness flow unchanged.

**Status: done** (release 0.4.x). Changes found while implementing: one
`git diff --patch-with-raw -z` is used (7.3); Git names no id for
working-tree content in raw entries, so `GitSource` computes it (2.5);
Git offers no FIFO among untracked files, so a FIFO never reaches a diff
(7.5); an unknown signing key is reported by Git as `untrusted` (7.9).
After a review of phase 1: the host check accepts any IP literal or
`localhost` on any port (0); unmerged paths are represented rather than
failing the view (2.4, 7.3); output is capped while it is read, Git runs
in a process group that is killed whole, and a reader that stops early
ends its command (7.2); the commit cache hands out copies and computes a
commit's stats once; history pages from below the base (2.2); an untracked
`.gitattributes` warns and untracked binary files get an id (2.4, 2.5).
After a second review: a `U` entry and a combined entry in one diff are
told apart by their kind, so a merge with several kinds of conflict no
longer fails the view, and a name holding a line shaped like a note keeps
it (2.4, 7.3); a reader that stops early ends Git's whole process group
whatever Git has done by then, and each command's pipes are closed once it
ends (7.2).
`go test -race` could not be run where this was implemented (no C
compiler); the concurrency test runs without it.

### 9.4 Phase 2: service and client (release 0.5.0)

The architecture switch. After this phase, llmvet needs its service, and
commits and ranges can be reviewed.

- `internal/daemon`: listeners, credentials (sockets from config, tokens),
  reviews and their lifecycle, `remoteSource`, caches, persistence,
  quotas and input validation (1.3–1.6, 7.6).
- `internal/client`: register, poll, answer requests, decision, reattach
  (`--review`), stderr messages, reconnect (3, 6.2).
- `internal/server`: the UI API (4) with authentication and headers (4.1,
  7.7), comments (5.1–5.3), prompt (6.3), finish.
- **Outdated comments, simple rule**: outdated when the commented file's
  blob id on the comment's side differs in its own view's current diff.
  Phase 4 replaces it with translation (5.6).
- `internal/prompt`: the formatter and sanitiser (6.3).
- CLI: `llmvet serve [--demo] [--dev-origin]`, `llmvet [--exit-code]
  [--json] [RANGE]`, `llmvet open`, `llmvet token create|list|revoke`.
  `--demo` with the sample data (8.10).
- Output contract complete: exit codes, `--json`, error messages (6.1–6.4).
- systemd user units (6.1). **Packaging check**: the snap is strictly
  confined; it gets its own `XDG_RUNTIME_DIR` (`/run/user/<uid>/snap.llmvet`)
  and runs services through snapd, not `~/.config/systemd/user`. Verify a
  user daemon (`daemon-scope: user`) with socket activation works in the
  snap; if not, the snap documents `llmvet serve` started by hand, and the
  units ship for non-snap installs.
- MCP becomes a client: `start_review` registers, `wait_for_review` waits
  for the decision and returns its text.
- Harness integrations (`share/llmvet-core.ts`, the skill) move to
  `--json` and branch on `decision`, so approve-with-notes isn't read as
  changes requested; a missing service is reported as such.
- **The current UI, ported**: it loads `/r/{id}`, reads the new API, and
  gets a plain `<select>` of views built from the stack (each uncommitted
  layer, each commit, all commits) in place of the staged toggle. Comments
  are stored on the server. The root page is a plain list of links to
  reviews. **Interim, deleted in phase 3.**
- Removed: `DiffFn`, `diff.Run`, `/api/diff`, `/api/submit`,
  `/api/approve`, the random-port flags, and phase 1's mapping.
- README and AGENTS.md describe the service, the client, the units and the
  container setup (bind-mount `sandbox.sock`, set `LLMVET_SERVER`).
- **Acceptance**:
  - The daemon and protocol rows of 7.9.
  - End to end, in one Go test: daemon in-process, real client against a
    temporary repository with `main..`, comment through the UI API on a
    commit view and on the staged view, finish; stdout matches 6.3 and the
    exit code matches 6.1, with and without `--exit-code`, and `--json`.
  - The daemon restarts mid-review: comments survive, the client
    reconnects and receives the decision.
  - The client is killed: the review is disconnected, still finishable;
    `--review` from the same credential gets the decision, from another
    credential `404`.
  - A review registered on `sandbox.sock` is untrusted; on `client.sock`,
    trusted.
  - The harness flow through the updated extension: approve, approve with
    notes, submit, discard.

**Status: done** (release 0.5.0). Changes found while implementing:
- The register body carries `hash_len` (40 or 64), the repository's hash
  length, so the daemon can check every id a client sends.
- A poll body carries `ack`: the client's last poll acknowledges the
  decision, and the summary reports `decision_delivered`.
- A comments view's `ViewDiff` carries `commits` (how many commits it
  spans) and `truncated` (the daemon cut the file list at its cap, 20 000);
  the daemon sets `truncated`, never a client.
- `review.Stack`, `Uncommitted` and `LayerStats` have JSON tags matching
  the examples in 4.3.
- Login codes are issued by the daemon over the trusted client socket
  (`POST /v1/login-code`, trusted credentials only) and redeemed by
  `POST /api/login`; `ui-secret` signs the session cookie, so a browser
  stays logged in across a daemon restart. `GET /api/session` answers 401
  when the browser isn't logged in.
- Reattaching is `POST /v1/reviews/{id}/attach`; an aborted review answers
  with `decision` `discard`, and the client exits 130.
- The daemon keeps a review's uncommitted views cached until a
  `stack_changed` event reports a change of content: one whose
  fingerprint differs from the last event's. The next request asks the
  client again and answers `If-None-Match` with 304 or the new ETag. The
  client also sends the event when signature checks finish, with the
  same fingerprint; that one marks the stack dirty, so the next request
  fetches the checked signatures, and leaves the views alone. The
  summary carries `stack_version`, which changes whenever the daemon
  holds a new stack, and `stack_events`, which counts the events: the
  UI fetches the stack again when either moves, and when the fingerprint
  changes.
- `anchor_text` is the commented lines as the shown diff gives them, not
  read from the blob; the blob is still pinned with the review for 5.4.
- A comment's JSON also carries `etag` (the diff it was made on),
  `old_path`, `commits`, `root` and `view_label`.
- Approving without comments prints nothing, in `text` as on stdout.
- A prompt built while the client is away and no stack was ever fetched
  says `(HEAD unknown)` in its scope line; such a comment's state of
  being outdated stays what it was.
- Short ids in the prompt and the labels are the first seven hex
  characters (the stack's `short`), not Git's `%h` abbreviation.
- `PUT /api/reviews/{id}/viewed` and `GET …/view/comments` belong to
  phase 4 (8.6, 5.5) and are not served yet; `GET …/blobs/{oid}` serves
  the blobs the daemon holds.
- The snap declares no daemon. Verified on Ubuntu 26.04 with snapd 2.78
  and snapcraft 9.3: snapd refuses a snap with a user daemon app until
  `experimental.user-daemons` is set; with it set, the daemon runs under
  strict confinement, the review flow works end to end and the kernel log
  shows no AppArmor denial. Socket activation doesn't work there: snapd
  generates socket units but its service unit has no `Sockets=`, so the
  daemon isn't handed the sockets and fails to bind them. The snap
  therefore documents `llmvet serve` started by hand, as 9.4 provides, and
  the units ship for non-snap installs. Its sockets are under
  `/run/user/<uid>/snap.llmvet/llmvet/`.
- After a first `go test -race` run on that VM: `Run` filled and `Close`
  read the daemon's servers without a lock, a review's record was written
  while another goroutine changed its fields, and the client could report to
  stderr after its loop had ended. All three are fixed; `go test -race
  ./...` now passes there three times over. Thirteen protections were each
  removed once with `go test -overlay` and the test that covers each
  failed.

After a review of phase 2:
- The client's loop owns the repository source and closes it when it
  ends; `Start` used to close it while the loop still read working-tree
  files.
- A review's cache knows its review id, so a pinned blob lands in that
  review's directory and survives a restart.
- With the client away, `stack` and `view` answer from the cache with
  `"stale": true` on both (4.2), and `503` only for what was never
  loaded. The ported UI shows a banner.
- The fingerprint (1.6) also hashes the staged blob ids and the
  working tree's size and modification time. The first one hashed the
  line counts only, so an in-place edit sent no `stack_changed` and the
  cached view served on; a round of re-asking on every request was
  replaced by this.
- The ported UI fetches the stack again when the summary's fingerprint
  changes, not only when `stack_version` does: the version only moves
  once the stack is fetched, so a new commit stayed invisible until a
  reload. A view is loaded again on the same change, and the prompt
  preview when `stack_version` moves: its scope line names the stack's
  HEAD.
- An answer for an uncommitted view that was on its way when the
  client reported a change of content answers its caller but isn't kept
  in the diff cache, as with the stack: the client may have computed it
  before the change and sent it in the poll that carries the event. A
  commits view's answer is always kept: the view can't change.
- Every reported change has two generations on the review. `stackGen`
  is bumped by every `stack_changed` event and guards the stack; the
  view generation is bumped only by an event whose fingerprint differs
  from the last event's and guards the uncommitted views, which it
  empties. The review keeps the last event's fingerprint (persisted;
  a record from before it has none and takes its first event as a
  change). The held stack's fingerprint isn't used for the comparison:
  fetching a stack overwrites it, so an event for a commit would match
  it. The first version had one generation, and the forced event that
  ends a signature check dropped the view the UI had fetched alongside
  the stack: the first comment on a new commit got 409 `view changed`.
- The summary's `stack_events` counts every `stack_changed` event
  (persisted). The UI fetches the stack again when it moves: an event
  that only says the signature checks finished changes neither the
  fingerprint nor `stack_version`, so the stack the UI held kept the
  signatures pending. The ported UI doesn't show signatures; the stack
  it holds now has the checked ones.
- The client sends `stack_changed` once per change (and once at the
  start, with the first fingerprint), not on every check, and honours
  `FingerprintEvery`.
- A discarded review's `decision` carries the 6.4 report with `decision:
  "discard"` and an empty `text`; `finish` answers the UI's `Decision`
  (`kind`, `text`, `json`) for all three outcomes.
- `ClientConnected` comes from the last poll. `login-code` needs a
  trusted credential. Revoking a token marks its open reviews
  disconnected, with their client keys dead and comments kept.
- The client listeners have a read timeout (95 s) and hold at most 64
  connections each; over it a connection is closed at once. A daemon
  that restarts while the old one still holds its socket waits up to 3 s
  for it; a failed start removes the sockets it bound.
- A file with more than 100 000 hunks is an error; the daemon sets
  `truncated` and `stale` itself; negative stats and commit counts are
  refused.
- A record over 64 MiB is refused on save as on load. Records are
  written outside the daemon's lock, by a writer that keeps the latest
  record of each review.
- The demo review never becomes disconnected and is never written.
- In `--json`, only a path that isn't valid UTF-8 is C-quoted, with
  `path_quoted: true`. In the prompt, a path with a C1 control is quoted
  byte by byte as Git does (`\302\233`).
- Bad `context`, `whitespace`, `limit` and `before` answer `400`.
- The `share/` outcome mapping is tested over the four decisions, the
  missing service and an interrupted client (`npm test` in `share/`);
  `just check` runs it.
- The MCP server reads on while a tool call blocks, so a
  `notifications/cancelled` for `wait_for_review` aborts the review (the
  daemon records it as discarded). `start_review` without a service
  names the address from `LLMVET_SERVER`.
- `llmvet mcp --help` prints the usage; `--help` after the client's
  flags prints it once and exits 0.
- The MCP server runs tool calls off its read loop but one at a time:
  a second `wait_for_review` is answered once the first ends, and two
  `start_review` calls leave one open review. At the end of stdin the
  calls in flight are cancelled and waited for, so a review one of
  them installs is aborted too.

Known issues, left for a later release:
- **MCP tool calls are serialised for their whole duration.** A
  `start_review` sent while `wait_for_review` blocks waits until the
  review ends; only `notifications/cancelled` for the wait releases it.
  A call cancelled while it waits for its turn still runs once it gets
  it: a cancelled `start_review` still starts a review.
- **The fingerprint uses size and modification time** for the working
  tree, as Git's index does: an edit that keeps a file's size within the
  filesystem's timestamp granularity goes unnoticed until the next
  change. With nanosecond timestamps (ext4, btrfs, xfs) this doesn't
  happen in practice.

### 9.5 Phase 3: the new UI (release 0.6.0)

Everything in section 8 except what phase 4 lists.

- Tokens and Tailwind wiring, layout, header with source badge, live
  status and warnings, stack with selection and out-of-scope history, view
  bar and commit details, file tree, diff with lazy rendering and special
  files, own comments (single and multi-line), drawer with prompt
  preview, Copy and finish buttons, end states, review list, banners,
  `SafeText` and invisible-character badges, shortcuts and overlay,
  accessibility (8.1–8.8).
- Vitest added to `just test` and `just check` (8.9).
- Removed: the ported UI from phase 2, `index.css`'s hand-written diff
  styles, `transform.ts` (moved to `lib/diff.ts`).
- **Acceptance**:
  - Vitest for `selection.ts`, `invisibles.ts`, `route.ts`.
  - On `--demo`, in both themes, each UX.md §12 deliverable matches its
    prototype, except the parts phase 4 builds: other-view comments (inline
    and at the file header) and their toggle, "N in other views", the
    comment rail, files collapsed as viewed and the viewed counter, context
    expansion and word-level highlights. Checked in a browser with
    screenshots.
  - A real review of a repository with a range, staged, unstaged and
    untracked changes: select a commit, a run, staged, unstaged; comment
    in each; the prompt preview equals stdout.
  - 1280×720 and 2560-wide layouts; keyboard-only run through select view,
    comment, open drawer, submit.

### 9.6 Phase 4: comments across views (release 0.7.0)

- `internal/linemap` (5.4); placements endpoint (5.5); outdated by
  translation, replacing phase 2's simple rule (5.6).
- UI: `OtherViewComment`, `FileHeaderComments`, the hide toggle, "N in
  other views" in the file tree, the comment rail (8.6).
- Viewed per file (`PUT …/viewed`), context expansion
  (`GET …/blobs/{oid}`), word-level highlights (8.6).
- **Acceptance**:
  - `linemap`: unchanged lines map, changed lines don't, duplicate lines
    map to the right occurrence, a range maps only when contiguous,
    identical ids short-circuit.
  - Placements with a fake `Source`: a comment on commit `a1b2c3d` appears
    inline in the run `a1b2c3d–e4f5a6b`; a comment on a line a later commit
    changes appears at the file header as "changed"; a comment on a removed
    line lands on the removed line; a staged comment becomes outdated when
    the agent edits the line and recovers when the edit is undone.
  - Deliverable 1's other-view parts match the prototype on `--demo`.

### 9.7 Phase 5: integrations and polish

- MCP tools gain a range argument (the handoff's non-goal, now in scope).
- OpenCode and Claude Code configurations, the pi and oh-my-pi extensions
  and the skill reviewed against the final behaviour.
- my-workshop: a generic example of mounting `sandbox.sock` and running
  the escrow gate with a host-side client (`my-workshop changes exec
  llmvet --exit-code @{upstream}..`), documented in llmvet's README without
  llmvet knowing about my-workshop.
- Remaining Should/Could items from UX.md not yet done, chosen then.

### 9.8 Not in this plan

From VISION.md, deliberately left for after phase 5: review rounds carried
across reviews, agent replies and the conversation loop, reviewing
untouched files, partial approval and history-rewrite requests, AI
pre-review, multi-repository sessions. The daemon, the persisted reviews
and the comment anchors are built so these can be added without changing
the anchor model.

## Decisions

- Range notation: `a1b2c3d–e4f5a6b (4 commits)` in the UI,
  `a1b2c3d^..e4f5a6b` in the prompt.
- The stack follows first parents; a merge is one layer.
- Signatures are checked lazily.
- Containers reach the daemon through a bind-mounted socket plus
  `LLMVET_SERVER`: generic configuration on my-workshop's side. The mounted
  socket is the untrusted `sandboxes` socket, never `client.sock` (1.6).
  One shared `sandbox.sock` for all sandboxes; per-sandbox tokens remain
  possible but aren't the recommended setup.
- No service running: the client fails with a clear message; llmvet ships
  systemd user units with socket activation (6.1).
- The prompt includes the commented lines, at most five per comment (6.3).
- The UI adds no runtime dependencies; Vitest is the only new dev
  dependency (8.2).
