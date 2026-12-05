# Prior art

Status: **decided**. We evaluated existing tools for reviewing agent work
(2026-12-05) and decided to keep building llmvet, borrowing ideas from the
two closest tools, Crit and Plannotator. This file records what they do
well, what we avoid, and the hostile-repository checks we used, so the
lessons carry into planning.

## Why we keep building llmvet

The core of llmvet's design is **views as separate review threads**: a
review of a commit range and a review of one commit inside it are different
conversations, each comment carries the view it was made in, and comments
from other views are shown where they apply (UX.md §3). No existing tool
does this. The closest ones either drop the view from the comment (Crit) or
label it inconsistently (Plannotator), and neither handles an untrusted
repository safely out of the box (see the results below).

## Candidates

Surveyed from their documentation; Crit and Plannotator were also tried
hands-on.

| Tool | Notes |
|---|---|
| [Crit](https://github.com/tomasz-tomczyk/crit) | Go, single binary. View toggles, commit picker with ranges, review rounds, per-comment agent replies. Tried. |
| [Plannotator](https://github.com/backnotprop/plannotator) | TS/Bun, very broad scope (plans, inbox, AI review). View picker, commit list, approve with notes. Tried. |
| [hunk](https://github.com/modem-dev/hunk) | Terminal-first; browser mode shows reviews only; comments are lost on close. |
| [Diffity](https://github.com/nilbuild/diffity) | Desktop app; ref picker, agent replies in threads, comments on files outside the diff. Not usable as a headless gate. |
| [difit](https://github.com/yoshiko-pg/difit) | Revision dropdown, comments per commit; no approve/request-changes. |
| [nittle](https://github.com/codywilliamson/nittle) | Feature-rich on paper (rounds, MCP, exit codes); one developer, very new. |
| [tuicr](https://github.com/agavra/tuicr) | Terminal UI; good export and persistence. |

## Hands-on results

Crit (main, via `go install`) and Plannotator v0.29.19, on a repository
with agent commits, staged, unstaged and untracked changes, and hostile
inputs.

| Check | Crit | Plannotator |
|---|---|---|
| Switch views in the UI | Yes, including commit ranges | Yes, but no commit ranges |
| Comment labelled with its view in the output | No | Commit comments yes; staged/unstaged only via the view of the submit |
| Approve vs request changes | `approved:` line on stderr; exit 0 always | `--json` `decision`; exit 0 always |
| Committed or untracked symlink to a file outside the repo | **Shows the target's content** | Shows the target path |
| Untracked symlink to a directory | Not followed | Target path |
| `../` or absolute path via the API | Rejected | Rejected |
| FIFO | Not listed; a direct API request hangs | Empty |
| `.gitattributes` marking a text file `binary` | Text shown | **"Binary files differ"** |
| Paths with tab, quote, backslash, `x b/` | Handled | Handled |
| Bidi override characters in code | Not made visible | Not made visible |
| Control characters in a commit subject | Visible placeholders | Not in the output |

## Ideas we borrow

From **Plannotator**:

- **Commit label on each comment** in the prompt: "Made on commit
  `823e0c0` ("Add OAuth callback handler"), anchored to that commit's diff".
  We extend this to every view (UX.md §6).
- **Approve with notes** and its framing: the notes are "non-blocking
  guidance, not a request for another revision". Matches UX.md §3.4.
- **Split submit button**: Send feedback, Send with an overall note,
  Approve with notes, Approve and discard comments.
- **A structured result**: `{"decision": …, "message": …}`, with the advice
  to identify the outcome by `decision`, never by message text. A natural
  shape for llmvet's `--json`.
- **A plain description of what a view includes**, e.g. "All changes since
  `main` (committed + uncommitted + untracked)" (UX.md §5.3).
- **Viewed progress** on the file list ("Changes 0/14").
- **Symlinks shown as their target path**, FIFOs never read.

From **Crit**:

- **Previous/next commit** controls in a single-commit view (UX.md §5.3).
- **A base picker** next to the scope, for changing what a range is
  compared against.
- **Review rounds**: comments carried forward into the next round, marked
  as such, with a round number; the agent replies per comment from the
  command line (`--reply-to`). Input for VISION.md §5.
- **A content anchor stored with each comment** (the text of the commented
  line). Useful for re-anchoring and for the agent to find the spot. Must
  only ever hold content llmvet read safely from the repository.
- **Headless comments from the command line**, so an agent or script can
  pre-annotate a review (VISION.md 2.9).
- **Settings that run programs or fetch from the network are global only**,
  never read from the reviewed repository.

## What we avoid

- Following symlinks or reading outside the repository (Crit).
- Letting in-repo `.gitattributes` hide text as binary (Plannotator).
- Comments that don't say which view they were made in (Crit), or that only
  say it for some views (Plannotator).
- Range selection through hidden modifiers ("Alt+click: through", Crit); the
  stack's shift-click and visible range band are the alternative (UX.md
  §5.2).
- Exit 0 for every outcome; llmvet has `--exit-code`.
- Appending the tool's own instructions to the agent prompt by default
  (Plannotator added "Do not change any code until we have discussed…"
  after detecting the agent).
- Invisible bidi and zero-width characters (both tools).

## Hostile-repository checks

The inputs used above, to reuse as acceptance tests for llmvet (see also
`LLMVET-HANDOFF.md` §6):

- a committed symlink and an untracked symlink to a file outside the
  repository, and an untracked symlink to a directory;
- a FIFO in the working tree;
- `../` and absolute paths sent to every endpoint that takes a path;
- a committed `.gitattributes` marking a text file `binary`;
- file names with a tab, a double quote, a backslash, and a directory
  named `x b`;
- a bidi override (`U+202E`) inside a code comment;
- a commit subject with an ANSI escape sequence and a BEL character.
