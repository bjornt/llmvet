# llmvet vision

Status: **brainstorming**. This document collects use cases, not commitments.
Nothing here has been checked for feasibility or cost; ideas marked _(wild)_
are deliberately speculative. Feasibility and planning come later.

## The one-line pitch

llmvet is where a human reviews what a coding agent did, on their own
machine, against their own Git history, and turns that review into precise
feedback the agent can act on.

## Where we are

Today llmvet shows `git diff` (optionally `--cached`) plus untracked files,
lets the reviewer leave line comments, and prints them as a prompt. That
covers exactly one moment: "the agent just edited files and hasn't
committed." Agents increasingly commit as they go, work in sandboxes whose
output arrives as commits (`my-workshop`'s escrow), and iterate over several
rounds. The single-diff model doesn't fit any of that.

## Where we're heading

**Long term: from one-shot command to conversation.** Today every review is
a separate process: llmvet starts, the reviewer submits, the prompt goes to
stdout, llmvet exits. The direction is a long-running llmvet service in which
submitting a review in the UI sends it straight to the agent; the agent
replies to each comment and pushes fixes, and the next round appears in the
same UI as a threaded conversation per comment (see sections 5 and 8.6).

**Now: a better review UI.** Before any of that, the priority is the review
surface itself: a redesigned UI, and selecting what to review: one commit, a
range of commits, staged changes, unstaged changes. Every selection is a
view, and comments are made in, and labelled with, the view they belong to.
Views act as separate review threads: a review of a range and a review of
one commit inside it are different conversations. The review can be copied
from the UI as well as printed to stdout. The UX requirements for this step
are in [UX.md](UX.md).

**An always-running service.** llmvet becomes a daemon on the reviewer's
host with a fixed address for the UI. The `llmvet` command run by the agent
is a client: it reads the repository and answers the service's requests,
so the agent can work inside a container while reviews always appear at the
same place. This is also the foundation for the conversation above. See
[PLAN.md](PLAN.md) §1.

**Build, don't adopt.** Existing tools were evaluated and llmvet continues,
borrowing ideas from Crit and Plannotator; see [PRIOR-ART.md](PRIOR-ART.md).

## Who uses it

- **The agent-heavy developer.** Runs several agents a day, often in
  parallel. Reviews in bursts. Wants to understand quickly what changed,
  catch the agent going off-plan, and send precise corrections without
  writing essays.
- **The sandbox operator.** Receives an agent's work as commits in a
  repository they didn't write (`my-workshop changes exec llmvet @{upstream}..`).
  Everything in it is untrusted. Needs a gate: approve or send back.
- **The agent harness.** Calls llmvet (CLI, MCP, extensions) and needs a
  stable contract: what was reviewed, and machine-readable feedback.

## Core idea: the review subject is a choice, not a fixed diff

Today the subject is implicitly "working tree vs HEAD". The vision is a
**review session** over a **scope** (what is on the table) in which the
reviewer chooses **views** (what they are looking at right now).

```mermaid
flowchart LR
  Scope["Scope (from CLI / MCP)<br/>range, branch, paths, uncommitted"] --> Session[Review session]
  Session --> V1[All changes]
  Session --> V2[One commit]
  Session --> V3[Commit sub-range]
  Session --> V4[Uncommitted layers]
  Session --> V5[Whole files / unchanged code]
  Session --> V6[Since last review round]
  V1 & V2 & V3 & V4 & V5 & V6 --> Comments[Anchored comments]
  Comments --> Output[Prompt / structured feedback / exit code]
```

## Use cases

### 1. Choosing what to review

1.1 **Uncommitted work (today's case).** Agent edited files, no commits.
Review working tree vs `HEAD` including untracked files.

1.2 **Uncommitted, by layer.** Toggle staged, unstaged, untracked
independently. "The agent staged what it thinks is done; show me the rest."

1.3 **The agent's commits.** `llmvet @{upstream}..` or `llmvet main..`: the
commit list appears in the UI, plus any uncommitted work on top.

1.4 **One commit.** Click a commit in the list and see only its diff. Step
with `j`/`k` (or "next commit") through the series like reading a patch
series on a mailing list.

1.5 **A sub-range of commits.** Shift-click commits 2–4 to see their
combined diff. Useful when the agent made "fix", "fix again", "actually fix"
commits that only make sense together.

1.6 **All changes.** Merge base → final state (working tree or range end) in
one diff: "what will land if I accept this".

1.7 **Arbitrary revisions.** `llmvet v1.2..v1.3`, `llmvet abc123`, a tag, a
stash entry, another branch. Anything Git can name.

1.8 **Unchanged files.** Open any file in the repository, even one no commit
touched, and comment on it. Reasons:
- "You should have updated `docs/api.md` too" needs a place to point at.
- "Use the helper in `internal/util/strings.go:40` instead" — comment on the
  helper itself.
- Reviewing a module the agent is _about_ to change (pre-review / planning).

1.9 **Whole-file view of a changed file.** Toggle from hunk view to the full
file with changes highlighted; expand context incrementally between hunks.

1.10 **Path scoping.** `llmvet main.. -- internal/server` narrows the scope;
in the UI, filter the file list by glob or directory.

1.11 **Review a directory/module without any diff.** `llmvet --files
internal/diff/` turns llmvet into a "read and annotate code" tool. The agent
receives comments on existing code ("refactor this", "this is the bug").
Useful for handing an agent a task with precise pointers.

1.12 **Worktrees and multiple repos.** _(wild)_ One session spanning several
worktrees (parallel agents) or repositories (a change that spans a library
and its consumer), with a switcher in the header.

### 2. Understanding what the agent did

2.1 **Commit list as a timeline.** Short SHA, subject, author/committer,
time, size (+/−), signature badge. Expand for the full message.

2.2 **Commit messages are reviewable.** Comment on a commit message like on
code: "subject is wrong", "mention the breaking change", "split this".

2.3 **Which commit touched this line?** In "All changes", hover a changed
line to see which commit introduced it (a blame restricted to the range).
Click to jump to that commit's view.

2.4 **Files changed by many commits.** Highlight churn: a file rewritten in
five commits is a smell worth seeing at a glance.

2.5 **Reverted-within-range noise.** Detect changes that were added and later
removed inside the range; offer to hide them in per-commit view or flag
them ("commit 3 undoes commit 1").

2.6 **Risk highlighting.** Flag files that deserve extra scrutiny regardless
of size: CI config, `.gitattributes`, `.gitignore`, hooks, lockfiles,
dependency manifests, `Dockerfile`, permission/mode changes, new
executables, symlinks, binaries, deleted tests, very large deletions,
secrets-looking strings. A "look here first" panel.

2.7 **Test vs implementation split.** Group or sort files so tests appear
next to (or before) the code they test. Flag "implementation changed, no
test changed" and "test weakened" (assertions removed, `skip` added).

2.8 **Generated and vendored files collapsed by default.** Lockfiles,
snapshots, `dist/`, protobuf output: listed with size, collapsed.

2.9 **Agent-supplied review guide.** The agent (via MCP or a file) provides
a walkthrough: intended reading order, a summary per commit, "this hunk is
mechanical", "this is the risky part". Shown alongside, never trusted as
truth. _(The reviewer should be able to tell agent claims from facts.)_

2.10 **Plan vs result.** _(wild)_ Show the task/plan the agent was given
next to the diff, and let the reviewer tick off plan items or comment
"not done".

2.11 **AI pre-review.** _(wild)_ Optionally run a second model over the diff
to pre-annotate suspicious spots, clearly labelled as machine suggestions
that the reviewer accepts, edits, or dismisses. Never sent to the agent
unless accepted.

### 3. Commenting

3.1 **Line and multi-line comments** on either side of the diff (today: one
line).

3.2 **File-level comments** ("this file shouldn't exist"), **commit-level
comments** ("split this commit"), and a **review summary** (overall
direction).

3.3 **Comments on unchanged code** (see 1.8), anchored by path + line at a
specific revision.

3.4 **Suggested changes.** Write the replacement text for a line range; the
agent receives an exact before/after. Possibly "apply suggestion" produces
a patch the agent can apply verbatim.

3.5 **Comment kinds.** Blocker / should-fix / nit / question / praise. The
prompt can tell the agent "fix blockers, consider nits, answer questions".
Praise matters too: "keep this approach" prevents an agent from "improving"
the good part.

3.6 **Canned comments and snippets.** "Add a test for this", "don't swallow
the error", "follow AGENTS.md". Personal library, keyboard-insertable.

3.7 **Comments that reference other code.** `@internal/util/strings.go:40`
inside a comment becomes a link in the UI and an exact pointer in the prompt.

3.8 **Mark as viewed.** Per file (and per commit), with progress shown.
Viewed state resets when the file changes in a later round.

### 4. Feedback and decisions

4.1 **Approve / request changes / abort** (today), usable as a shell gate
(`--exit-code`: approve 0, changes requested 1, abort 130).

4.2 **Precise anchors in the prompt.** Every comment says which view it was
made in (commit SHA, all changes, uncommitted layer, unchanged file at rev)
so the agent can map it exactly.

4.3 **Partial approval.** "Commits 1–3 are good, rework 4 and 5." The output
says which commits are accepted. A harness could keep 1–3 and have the agent
redo the rest.

4.4 **History-shaping instructions.** Structured requests the agent can
follow: squash these, split that, reword this message, drop this commit,
reorder. Expressed as review actions, delivered as text (llmvet never
rewrites history itself).

4.5 **Structured output.** Besides the human-readable prompt, emit JSON
(`--format json`) with anchors, kinds, and decisions for harnesses that want
to process feedback programmatically.

4.6 **Prompt preview.** See the exact text the agent will receive before
submitting; edit the preamble.

4.7 **Send to a different agent.** _(wild)_ Copy the feedback as a
self-contained task ("here is the repo state, here are the comments") to
hand to a fresh agent instead of the one that wrote the code.

### 5. Iterating over rounds

Agent work is a loop: review → feedback → new commits or amended commits →
review again. Today each run starts from nothing.

5.1 **Persistent review state.** Comments, viewed marks, and decisions
survive across runs of llmvet on the same scope (stored locally, outside the
repo, e.g. under XDG state or in a `refs/notes`-like private ref).

5.2 **"Since last review."** The default view in round 2 is what changed
since the reviewer last looked, not the whole range again. Works when the
agent added commits _and_ when it rewrote them (range-diff / interdiff of
the old and new series).

5.3 **Comment threads with resolution.** Previous comments reappear,
re-anchored to the new code where possible, marked outdated where not. The
reviewer resolves them or keeps them open.

5.4 **Agent replies.** The agent answers comments ("fixed in abc123",
"didn't do this because …") via MCP or a reply file; replies show inline
in round 2. The reviewer sees which comments the agent claims to have
addressed and verifies.

5.5 **Unresolved comments block approval** (optionally): "you still have 2
open blockers" before approve.

5.6 **Review history.** A timeline of rounds: what was asked, what changed,
how long the loop took. _(wild)_ Stats on how often a given agent/model
needed rework.

### 6. Trust and safety (untrusted checkouts)

Everything the agent produced is untrusted: messages, identities, file names,
contents, symlinks, `.gitattributes`. llmvet treats a review like a pull
request from a stranger.

6.1 **Signature status per commit**, verified against the reviewer's
keyring/allowed signers, not the repository's.

6.2 **Never follow symlinks, never block on special files, never read
outside the repository.** Symlinks shown as "symlink → target".

6.3 **Attributes can't hide content.** `.gitattributes` cannot turn a text
diff into "Binary files differ"; changes to it are warned about.

6.4 **No external programs during review.** No ext-diff, no textconv, no
hooks.

6.5 **Hostile names don't break the review.** Quoted paths, control
characters, look-alike Unicode (`раsswd` with Cyrillic letters) flagged.

6.6 **Invisible characters made visible.** Bidi overrides, zero-width
characters, trailing whitespace, mixed line endings, homoglyphs in
identifiers: rendered visibly so "Trojan Source" style tricks show up.

6.7 **Terminal-safe output.** Agent-controlled text that reaches stdout is
stripped of control sequences.

### 7. Ergonomics

7.1 **Keyboard-first.** Next/previous file, hunk, commit, comment; comment
on current line; mark viewed; approve. Vim-ish bindings.

7.2 **Diff controls.** Unified/split, ignore whitespace, word-level
highlighting, detect moves/renames/copies, context size.

7.3 **Syntax highlighting** and language-aware folding.

7.4 **Search** across the diff and across the repository (for 1.8).

7.5 **Fast on big changes.** Agents produce 5 000-line diffs. Lazy-load
files, virtualize lists, show sizes before loading.

7.6 **Open in editor.** Click a line to open it in `$EDITOR`/VS Code at that
position.

7.7 **Runs from anywhere.** `llmvet` in a subdirectory, in a worktree, in a
sandbox escrow; no assumptions about the harness.

### 8. Integration

8.1 **CLI**: `llmvet [RANGE] [-- PATHS…]`, `--files`, `--exit-code`,
`--format`.

8.2 **MCP**: the agent requests a review of a scope ("review my last 3
commits") and receives structured feedback; can attach a review guide
(2.9) and replies (5.4).

8.3 **Harness extensions** (pi, oh-my-pi, Claude Code, opencode). The
current extensions, skill, and MCP server aren't a compatibility
constraint; they may be reworked or replaced by something better (such as
the long-running service).

8.4 **Shell pipelines.** `fetch && llmvet --exit-code @{upstream}.. && pull`
as the sandbox gate.

8.5 **Remote/headless.** _(wild)_ Review from another machine or a phone
over an authenticated tunnel while agents run on a workstation.

8.6 **Multiple pending reviews.** _(wild)_ One llmvet instance as a review
inbox: several agents queue review requests; the reviewer works through
them.

## Tentative non-goals

- Knowing anything about `my-workshop`, sandboxes, or specific harnesses.
- Editing code or rewriting history from the UI.
- Being a hosted/multi-user code-review platform (GitHub/Gerrit replacement).
- Trusting anything inside the reviewed repository.

## Open questions

- Is "review unchanged files" (1.8, 1.11) part of the same session model, or
  a separate mode?
- Where does persistent state live (5.1), and what identifies "the same
  review" across runs when the agent rewrites history?
- How much structure do comments carry (kinds, suggestions, history
  actions) before it gets in the way of quick reviewing?
- Should the agent be able to talk back (2.9, 5.4), and how do we keep agent
  claims visually separate from verified facts?
- Which of these does the MCP/harness contract need, versus the human-only
  CLI flow?
