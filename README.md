# llmvet

llmvet is a local code-review tool for LLM/agent harnesses. It shows a diff in
the browser, lets a human reviewer leave inline comments, and then prints a
prompt (with the comments) to stdout for the agent to consume.

When the reviewer approves without changes, llmvet exits with code 0 and no
output. When they submit comments, the prompt is written to stdout — the agent
can capture it from there.

## Usage

### Agent harness

An agent calls llmvet after making changes to the working tree:

```
bin/llmvet
```

This starts a local web server, opens a browser tab showing the diff, and
blocks until the reviewer either submits comments or approves. When the
reviewer submits, the review prompt (one `> `-blockquoted comment per inline
note) is printed to stdout, which the agent can capture and act on.

### Manual / CLI

You can run the review yourself from the command line. The output is the same
prompt format that an agent would see — copy it into your LLM context:

```
bin/llmvet
# opens http://127.0.0.1:<port>/ in your browser
# review the diff, leave comments, click Submit
# the prompt with comments is printed to stdout
```

Options:

- `-port <n>` — bind on a specific TCP port (default: random free port)
- `-no-open` — print the URL instead of opening the browser automatically

### Exit codes

| Code | Meaning |
|------|---------|
| 0    | Approved (no output) or submitted (prompt on stdout) |
| 130  | Review aborted (Ctrl-C, SIGTERM, browser closed without acting) |

## Build

```
just web    # build the frontend bundle (writes internal/assets/dist/)
just build  # compile bin/llmvet with the bundle embedded
just test   # run Go tests
just clean  # remove build artifacts
```

`just build` runs `just web` first because `//go:embed` requires the vite
output to exist at compile time.

## Releases

Every commit merged to `main` passes `check` and is then built as a snap and
published to the Snap Store's `edge` channel (`.github/workflows/snap.yml`). The
`release` workflow (`.github/workflows/release.yml`) releases such a commit to
the `stable` channel and creates the GitHub Release; it builds nothing.

To release:

1. Bump `var Version` in `cmd/llmvet/main.go` and merge to `main`.
2. Wait for that commit's snap to reach the `edge` channel and test it
   (`sudo snap install llmvet --edge`).
3. Start the `release` workflow from the Actions tab with that version (and the
   commit's SHA as `ref`, if `main` has moved on since).

The workflow first checks that the version matches `var Version` and that the
store holds that commit for both `amd64` and `arm64` (adjust `--arches` in the
workflow to change that set; a missing architecture fails the release rather
than shipping a partial set). Only then does it release those store revisions
to `stable`, create and push the tag (`v0.2.0` for version `0.2.0`), and draft
the GitHub Release with:

- `llmvet_<version>_<arch>.snap` — the published snap, per architecture
- `llmvet_<version>_<arch>` — the executable extracted from that snap
- `SHA256SUMS` — checksums over every attached file

A run that fails before the tag step leaves nothing behind: fix the cause and
start it again. If it fails after the tag was pushed, starting it again for the
same version and commit finishes the release without moving the tag. Review
the draft release and publish it when ready.

The released executables are byte-identical to what Snap Store users get —
they are extracted from the published snaps, not rebuilt.
