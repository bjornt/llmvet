# llmvet UX requirements: views, commits, and a redesigned review UI

Status: **requirements for design**. This is the brief for designing the
next llmvet UI (with Open Design). It covers what the UI must let a reviewer
do and how it should behave, not how it is implemented. The broader
direction is in [VISION.md](VISION.md).

Priorities use **Must** (needed for this step), **Should** (expected, can
slip), **Could** (nice to have, design space for it is welcome).

## 1. Context

llmvet is a local code-review tool for work done by LLM coding agents. A
long-running llmvet service on the reviewer's machine serves the review UI
at a fixed address (`http://127.0.0.1:7417`). An agent (or the developer)
runs `llmvet` in the repository, possibly inside a container; the review
appears in the UI; the reviewer reads the changes, leaves inline comments,
and then either **submits** the review (the comments become a prompt the
agent reads) or **approves** it (no changes needed). Several reviews, from
several repositories and agents, can be open at once. The architecture is
in [PLAN.md](PLAN.md) §1.

### What the UI is today

- Header: `llmvet` title, a Unstaged/Staged toggle, a "hide untracked"
  checkbox, unified/split toggle, totals (files, +/−, comments), Submit and
  Approve buttons.
- Left sidebar: flat file list with +/− counts and comment counts.
- Main area: every file's diff stacked vertically (`react-diff-view`), sticky
  file path bars, syntax highlighting, click a line number to comment on a
  single line. Comments can be edited and deleted.
- After submit/approve, a blank "You can close this tab" screen.
- The prompt only goes to stdout; the reviewer never sees it.

### What's wrong with it

- Only one moment can be reviewed: uncommitted changes. Agents usually
  commit, so their work is invisible.
- Staged vs unstaged is a binary toggle; there's no way to see "everything".
- No sense of where you are: no repository, branch, or scope shown.
- Visually plain, low hierarchy; file headers, hunks, and comments blend
  together. Comments are hard to spot in long diffs.
- No overview of the comments you've written, and no preview of what the
  agent will receive.
- The result is only on stdout. If the agent's harness swallows it, or the
  reviewer wants to paste it elsewhere, it's lost.

## 2. Users and situations

- **Agent-heavy developer.** Reviews several agent sessions a day, often
  right after the agent finishes. Wants to skim the commit series, dig into
  the one commit that matters, and send short, precise comments. Comfortable
  with Git vocabulary (SHA, HEAD, staged, range).
- **Sandbox gatekeeper.** Reviews an agent's commits fetched from a sandbox
  before integrating them. Everything shown (commit messages, author names,
  file names, contents) is untrusted. Wants to approve or send back.

Typical session: 2–15 commits, 5–60 files, up to a few thousand changed
lines; 0–30 comments. Sessions last from 30 seconds (skim and approve) to
30+ minutes.

Environment: desktop browser on a laptop or large monitor. Design for
1440×900 first, must work from 1280×720, should use space well on 2560 wide.
No mobile layout.

## 3. Concepts the UI must make visible

### 3.1 The stack

The reviewable history is a linear stack, newest at the top (like
`git log`). The reviewer reads down from the latest work until the base
marker, so how many commits are new is obvious without counting or knowing
the range in advance:

```text
  Unstaged      working tree (includes untracked files)
  Staged        index
  ─────────────
  e4f5a6b       HEAD   "Add token refresh test"
  c3d4e5f              "Validate token expiry"
  a1b2c3d              "Add OAuth callback handler"
  ─────────────
  9f8e7d6       base   (not reviewed; the range starts after it)
```

- **Commits** come from the range given on the command line (e.g.
  `llmvet main..`), first-parent order. With no range, the stack has only
  the uncommitted layers, but see 3.5.
- **Staged** is HEAD → index. **Unstaged** is index → working tree, plus
  untracked files as added files. Either may be empty and is then shown
  disabled with "no changes".
- If the range end isn't HEAD, the uncommitted layers aren't part of the
  stack (they don't sit on top of the range).
- The **HEAD line** divides the stack into two groups: commits below it,
  uncommitted layers above it. No view crosses it (3.2).
- Each entry in the stack is a **layer**: it is the diff from the entry
  below it to itself.

### 3.2 Views

A **view** is a contiguous selection within one group of the stack:
either commits or uncommitted layers, never both. The diff shown is from
the layer below the selection to the top of the selection.

| Selection | View name in UI | Diff |
|---|---|---|
| One commit | `a1b2c3d Add OAuth callback handler` | commit vs its first parent |
| Contiguous commits | `a1b2c3d–e4f5a6b (3 commits)` | parent of oldest → newest |
| Staged | `Staged` | HEAD → index |
| Unstaged | `Unstaged` | index → working tree + untracked |
| Staged + Unstaged | `Uncommitted` | HEAD → working tree + untracked |
| All commits | `All commits (4)` | base → range end |

Rules:

- **Must**: a view is always contiguous and never crosses the HEAD line.
  Shift-click on the other side of the HEAD line starts a new selection at
  the clicked row instead of extending; the UI never silently changes what
  a selection means.
- **Must**: the current view is always visible (header and highlighted in
  the stack) with its name and diff stats (files, +, −).
- **Must**: every view has a stable, human-readable name; comments carry it
  (3.3).
- **Must**: the view is part of the URL, so reload and back/forward keep it.
- **Should**: untracked files remain filterable within Unstaged (today's
  "hide untracked", now a file-list filter, not a header control).

### 3.3 Comments belong to a view

- **Must**: a comment is made in a view and permanently labelled with it.
  Line numbers refer to that view's old/new side, as today.
- **Must**: comments from other views are visible in the current view when
  they concern the same file, so the reviewer sees what's already been said
  about it:
  - **Inline**, at the translated line. Every view side is a concrete
    version of the file (a commit, the index, or the working tree), so the
    comment's line is translated through a line diff between the version it
    was written on and the version shown, as Gerrit and GitHub do when
    carrying comments forward. This is exact, also when the same line
    content appears several times in the file.
  - **On the removed line**, when the line exists only on the shown view's
    old side (e.g. a later commit in the view deletes it).
  - **At the file header** otherwise, with the reason: the line changed
    between the two versions ("line changed since"), or it falls outside
    the shown hunks (with its line number; expanding context reveals it
    inline). The header reads "2 comments on this file in other views",
    expandable to the list.
- **Must**: other-view comments look clearly different from the current
  view's own comments: muted surface, a chip naming their view
  (`a1b2c3d`, `Staged`), collapsed to one line by default, expandable. They
  aren't editable in place; "Go to view" switches to their own view, where
  they're editable.
- **Must**: a toggle to hide other-view comments (on by default).
- **Must**: the stack shows a comment count on every entry/view that has
  comments; the file list shows "N in other views" per file; the review
  panel (5.6) lists all comments grouped by view.
- **Must**: clicking a comment anywhere it's listed switches to its view and
  scrolls to it.
- **Must**: a comment is never silently dropped. If its view stops existing
  (the agent rewrote a commit, HEAD moved, a layer became empty), the
  comment stays in the review, marked **outdated**, still editable and still
  included in the output with its original label.

### 3.4 The review

One review per `llmvet` invocation, containing all comments across all
views, plus an optional overall comment. Ending the review means:

- **Submit**: request changes; the comments go to the agent to act on.
- **Approve**: accept the work. Comments are allowed and are delivered as
  notes that don't require changes (not every comment is a defect: a
  question, an observation for later, praise).
- **Discard**: abort the review explicitly. Closing the tab does nothing:
  the review stays open in the service and can be reopened from the review
  list (5.10).

The text the agent receives is the **review prompt**; its framing differs
between Submit and Approve (6).

### 3.5 Scope expansion

- **Should**: with no range argument (the harness case), the stack still
  shows HEAD's recent first-parent history below the uncommitted layers,
  greyed out as "outside the requested scope", with "show earlier commits".
  Selecting one brings it into a view. Agents often commit even when the
  harness asked for an uncommitted review.
- **Could**: the same for commits older than the range base.

## 4. Layout

Three regions plus a header. Wireframe for orientation only, not a
visual design:

```text
┌──────────────────────────────────────────────────────────────────────────────┐
│ llmvet · payments-api · agent/oauth-refresh · main..HEAD         [Review (7)]│
├────────────────────┬─────────────────────────────────────────────────────────┤
│ STACK              │ View: a1b2c3d–e4f5a6b (4 commits)     7 files +245 −16  │
│ ○ Unstaged    +25  │ [Unified|Split]  [Whitespace]  [Expand all]             │
│ ○ Staged      +12  ├─────────────────────────────────────────────────────────┤
│ ─ HEAD ─────────── │ ┌ Commits in this view ───────────────────────────────┐ │
│ ┃ e4f5a6b Add to… 2│ │ e4f5a6b Add token refresh tests    Claude 2h  ✓ sig │ │
│ ┃ c3d4e5f Valida… 1│ │ c3d4e5f Validate token expiry…     Claude 2h  ✓ sig │ │
│ ┃ b2c3d4e fix      │ │ b2c3d4e fix                        Claude 3h  – none│ │
│ ┃ a1b2c3d Add OA…  │ │ a1b2c3d Add OAuth callback handler Claude 3h  ✓ sig │ │
│ ─ base 9f8e7d6 ─── │ └─────────────────────────────────────────────────────┘ │
│   show earlier…    │ ▾ internal/auth/callback.go   M  +70 −2   ☐ Viewed      │
├────────────────────┤    42  + if tok.Expiry.Before(now) {                    │
│ FILES (7)   filter │       ┃ 💬 Why not reuse validateToken()?     [edit]    │
│ ▾ internal/auth    │    43  +     return errExpired                          │
│   callback.go  ●2  │ ▾ internal/auth/refresh_test.go  A  +120                │
│   token.go     ●1  │    ...                                                  │
│ ▸ cmd/server       │                                                         │
```

- **Must**: stack and file list are both visible without extra clicks on a
  1440-wide screen. Left column width is resizable or at least collapsible.
- **Must**: the header and current-view bar stay visible while scrolling.
- **Should**: the review panel opens as a right-hand drawer (overlaying or
  pushing the diff), not a separate page, so the diff stays in context.
- **Should**: a focus mode hides both side columns for wide split diffs.

## 5. Components and behaviour

### 5.1 Header

- **Must**: product mark, repository name (directory), current branch,
  requested scope as given on the command line (`main..HEAD`, or
  "uncommitted changes").
- **Must**: the primary action "Review" with comment count, opening the
  review panel (5.6). Submit/Approve live there, not as two equal buttons in
  the header; approving by accident is too easy today.
- **Must**: where the review's data comes from and whether it's live: the
  client's host label (e.g. `sandbox-oauth-1` or `host`), whether that
  client is trusted (on the reviewer's host) or runs in the agent's
  environment, and connected / disconnected.
- **Should**: warnings area for things that need attention regardless of
  view (e.g. "`.gitattributes` changed in this range", "3 comments are
  outdated").

### 5.2 Stack (view selector)

- **Must**: one row per layer, newest at the top (matching `git log`).
  Uncommitted layers above a HEAD marker; base marker at the bottom.
- **Must**: commit rows show short SHA, subject (truncated, full on
  hover/expand), relative time, and comment count. Uncommitted rows show
  their name and +/− counts.
- **Must**: click selects a single layer; shift-click (or drag) selects a
  contiguous range within the same group; dedicated "All commits" and
  "Uncommitted" controls select a whole group.
- **Must**: selected range is visually continuous (a band spanning the
  rows), so it reads as "from here to here".
- **Must**: keyboard: up/down moves, shift+up/down extends, Enter applies.
- **Must**: empty layers (no staged changes) are shown but disabled.
- **Should**: commit rows show author when it differs from the majority,
  and a signature badge when signature data exists (good / bad / unknown /
  unsigned), never relying on colour alone.
- **Should**: merge commits marked; their view is "against first parent".
- **Should**: per-row change size indicator (small bar) so big commits
  stand out.
- **Could**: per-row "viewed" progress (files viewed / files in commit).

### 5.3 View bar and commit details

- **Must**: view name, files changed, +/−, unified/split toggle.
- **Must**: a plain one-line description of what the view includes, e.g.
  "4 commits a1b2c3d–e4f5a6b; uncommitted changes not included" or
  "Unstaged changes, including 1 untracked file".
- **Must**: in a single-commit view, previous/next commit controls (also
  `J`/`K`, see 7).
- **Must**: for a single-commit view, the full commit message (subject +
  body), full SHA with copy button, author and committer (name, email,
  date), parents.
- **Must**: for a multi-commit view, a compact list of the commits it
  contains, each clickable to narrow the view to it.
- **Should**: ignore-whitespace toggle, expand/collapse all files.
- **Could**: comment on the commit message itself (commit-level comment).

### 5.4 File list

- **Must**: files of the current view, with status (added, modified,
  deleted, renamed with old → new, binary, symlink), +/− counts, and comment
  counts for this view.
- **Must**: tree view grouped by directory, with a flat-list option.
- **Must**: clicking scrolls the diff to the file; the file currently in
  view is highlighted as you scroll.
- **Must**: filter by path substring; filter untracked in views that include
  Unstaged.
- **Should**: "Viewed" checkbox per file per view (mirrors the one on the
  file header), with progress (`7/12 viewed`). Viewed files collapse.
- **Should**: "N comments in other views" hint per file.

### 5.5 Diff area

- **Must**: per-file header that sticks while scrolling the file: path
  (with directory dimmed, filename emphasised), status, +/−, collapse
  toggle, Viewed checkbox, copy-path button.
- **Must**: unified and split layouts, syntax highlighting, hunk headers
  with the enclosing function/section where available.
- **Must**: comment on any line, either side: hover shows an add-comment
  affordance in the gutter; click opens the composer inline below the line.
  Also reachable by keyboard.
- **Must**: inline comments stand out clearly from code (distinct surface,
  accent edge), show their view label only when it adds information (in
  the current view it's implied), and offer edit/delete.
- **Must**: other-view comments inline or at the file header, as described
  in 3.3.
- **Must**: comment composer: multi-line textarea, Markdown-ish plain text,
  Cmd/Ctrl+Enter saves, Esc cancels (confirm if text was typed), autofocus.
- **Should**: multi-line comments: drag or shift-click in the gutter to
  select a line range; the comment anchors to the range.
- **Should**: expand context between hunks and above/below the first/last
  hunk.
- **Should**: large files (e.g. > 1000 changed lines), generated files and
  lockfiles collapsed by default with size shown and "load diff".
- **Should**: binary, symlink ("symlink → target", target changes old → new),
  mode-change-only and special files have their own compact
  representations instead of an empty diff.
- **Should**: word-level highlighting within changed lines.
- **Could**: comment on a whole file (from the file header).

### 5.6 Review panel

The place to see and finish the review. Opened from the header button, a
shortcut, or automatically when the reviewer presses Submit/Approve.

- **Must**: all comments grouped by view (in stack order), then by file and
  line. Each shows its view label, location, and body; click navigates;
  edit and delete in place. Outdated comments listed with a clear marker.
- **Must**: optional overall comment (free text) placed at the top of the
  prompt.
- **Must**: **prompt preview**: the exact text the agent will receive,
  updated live, in monospace.
- **Must**: **Copy review** button copying exactly that text to the
  clipboard, with confirmation ("Copied"). Copying does not end the review.
- **Must**: **Submit review** (request changes; primary when there are
  comments) and **Approve** (primary when there are none).
- **Must**: Approve with comments is allowed without a warning dialog. The
  buttons make the difference clear, e.g. "Approve with 3 notes", and the
  prompt preview switches to the approval framing (6) while hovering or
  focusing Approve. Submit with no comments and no overall comment is
  disabled.
- **Should**: copy formats: plain prompt (default), Markdown (with headings
  per view and code links), maybe JSON later. Keep one obvious default.
- **Could**: per-comment toggle to exclude it from the prompt without
  deleting it.

### 5.7 After submit / approve

- **Must**: a clear end state saying what happened (changes requested
  with N comments / approved / approved with N notes) and that the agent
  has received it (or that it was printed to stdout).
- **Must**: whenever there was text (submit, or approve with notes), the
  prompt is still shown with **Copy review**, so it can be recovered if the
  harness lost stdout.
- **Should**: a read-only summary of the comments, not a blank page.

### 5.8 Live updates

The repository can change while the review is open (the agent is still
running, or the developer commits).

- **Must**: content never shifts under the reader. When the current view's
  diff changes, show a non-blocking banner ("This view changed · Reload");
  reload keeps scroll position on the same file where possible.
- **Must**: new commits appear in the stack marked as new; disappearing
  commits are removed from the stack, and their comments become outdated
  (3.3).
- **Should**: the stack updates without a banner (it's navigation, not
  content), but must not change the current selection's meaning. If the
  selected range no longer exists, keep showing the last loaded diff with
  an "outdated view" banner.

### 5.9 Empty, loading, error states

- **Must**: no changes at all ("Nothing to review": stack empty and no
  uncommitted changes), with the scope shown so the reviewer can see why.
- **Must**: selected view has no file changes (e.g. empty commit).
- **Must**: loading skeletons for stack and diff (not a blank page with
  "Loading diff...").
- **Must**: client disconnected (the agent's `llmvet` process or its
  container is gone): persistent banner; comments and views already loaded
  stay readable and commentable; views never loaded show as unavailable;
  Submit/Approve/Copy still work, and the agent receives the result if it
  reconnects.
- **Must**: service unreachable (the daemon itself stopped): persistent
  banner, comments kept on screen; nothing is lost, since the service
  persists the review.
- **Must**: Git error (e.g. invalid range): readable message with the
  failing command's summary.

### 5.10 Review list (home page)

- **Must**: the UI's root lists every review: repository, branch, scope,
  client host label and trust, state (open, disconnected, finished,
  discarded), comment count, when it was opened. Open reviews first, newest
  first.
- **Must**: each review has a stable URL (`/r/<id>`); a client prints it, and
  a bookmarked or reloaded tab returns to the same review.
- **Should**: a new review arriving while the list is open appears without a
  reload, highlighted.
- **Should**: finished reviews are read-only and show the text that was
  sent, with Copy.
- **Could**: a browser notification or tab-title count when a new review
  arrives.

## 6. Review prompt format (what Copy and stdout produce)

The UI shows and copies exactly what goes to stdout. Each comment is
prefixed with its view so the agent can map it. Illustrative; the exact
format is in [PLAN.md](PLAN.md) §6.3:

```text
The reviewer left the following comments on your changes. Address each one, then re-run the review.

Overall:
> Good direction. Please squash the two test commits.

Commit a1b2c3d (Add OAuth callback handler): internal/auth/callback.go:42 (added line)
> Why not reuse validateToken()?

Commits a1b2c3d^..e4f5a6b (4 commits): internal/auth/token.go:10-14 (added lines)
> This block duplicates the helper in util.go.

Staged: docs/notes.md:3 (added line)
> Drop this before committing.

Unstaged: web/src/App.tsx:7 (removed line)
> Keep this import, it's used in production builds.
```

- **Must**: the prompt is printed to stdout for both Submit and Approve
  with notes. Approve without any comments prints nothing.
- **Must**: agent-controlled text in labels (commit subjects, paths) is
  sanitised of control characters before display or output.

Approving with comments uses an approval framing, so the agent knows that
nothing is required:

```text
The reviewer approved your changes and left the following notes. No changes are required.

Commit c3d4e5f (Validate token expiry before refresh): internal/auth/token.go:57 (added line)
> Nice, this is much clearer than the old check.
```

- **Must**: the approval and request-changes framings are unmistakable in
  the first line, for the agent and for the reviewer reading the preview.
  Without `--exit-code`, the first line is the only thing that tells the
  two apart, since both exit 0.

## 7. Keyboard

- **Must**: every core action is keyboard-reachable; a `?` overlay lists
  shortcuts. Shortcuts never fire while typing in a text field.
- **Should** (suggested bindings; design may refine):

| Key | Action |
|---|---|
| `j` / `k` | next / previous file |
| `n` / `p` | next / previous hunk |
| `J` / `K` | next / previous commit (moves a single-commit view) |
| `[` / `]` | previous / next comment across all views |
| `c` | comment on focused line |
| `v` | toggle Viewed on current file |
| `s` | toggle unified/split |
| `r` | open review panel |
| `Ctrl/Cmd+Enter` | save comment; in review panel: submit |
| `Esc` | cancel composer / close panel |

## 8. Visual direction

- A tool for focused reading of dense code: calm, high information density,
  strong hierarchy. Code is the hero; chrome recedes.
- Light and dark themes, following the system by default, with a manual
  toggle. Both are first-class (many reviewers live in dark mode).
- Monospace for code, SHAs, paths; a clean sans for UI text. Paths show the
  filename emphasised and the directory dimmed.
- Colour semantics: additions/deletions (green/red family, colour-blind
  safe, always paired with `+`/`−` or icons), one accent colour for
  comments and selection, a warning colour for untrusted/attention items,
  a neutral for outdated.
- Comments must be findable at a glance when scrolling fast (e.g. accent
  bar in the gutter and the scrollbar/minimap).
- The stack should read as a vertical timeline (dots and a connecting line,
  HEAD and base markers), with the selected range as a continuous band.
- References for tone and density, not to copy: GitHub's PR "Files
  changed" view, Gerrit's patch-set navigation, Graphite's stack sidebar,
  Sublime Merge / Fork commit lists, Linear's keyboard-first calm UI.

### 8.1 Design system: `linear-app`, adapted

In Open Design, use the **`linear-app`** design system as the base. It
fits llmvet: dense and calm, hierarchy through shades of grey rather than
colour, nearly invisible borders, dark-first, and a single accent colour
(indigo-violet `#5e6ad2` / `#7170ff`). That accent marks comments and
selection without competing with the diff's red and green.

Its `DESIGN.md` describes Linear's marketing site, not the app, and
conflicts with this brief in places. Apply these adjustments:

- **Fonts.** Replace Inter Variable and Berkeley Mono (commercial) with
  embedded Inter, or the system sans stack, and the system monospace stack
  (`ui-monospace, SFMono-Regular, Menlo, Consolas, monospace`). No fonts
  are loaded from the network (11).
- **Themes.** It defines only a dark theme. Derive an equal light theme
  from the same tokens: the same grey steps inverted, the same accent
  adjusted for contrast. The system setting picks the theme by default.
- **Type scale.** Ignore the display sizes (72/64/48px) and their tight
  negative letter-spacing; llmvet has no hero sections. Use app-sized
  type: roughly 12–14px for UI text and 12–13px for code, with weight
  (Linear's 510) rather than size carrying emphasis.
- **Colour.** Keep the accent as the only brand colour. Add what llmvet
  needs on top: colour-blind-safe add/delete colours for the diff, a
  warning colour for untrusted or attention items, and a neutral for
  outdated and other-view comments. Linear's success green is not reused
  for added lines.
- **Contrast.** The 5–8% white borders are fine for chrome, but diff
  backgrounds, word-level highlights, and muted comments from other views
  must still meet WCAG AA in both themes (9).
- **Components.** Ignore marketing patterns (hero sections, glow effects,
  large cards). Keep the restrained buttons and the layered surfaces (with
  inset shadows) for panels and drawers.

If `linear-app` turns out too branded, `vercel` is the fallback (light
first, Geist Sans and Geist Mono, which are open-licensed and embeddable),
with its several workflow accent colours reduced to one.

## 9. Accessibility

- **Must**: WCAG AA contrast for text and diff backgrounds in both themes.
- **Must**: visible focus states; all interactive elements reachable and
  operable by keyboard; correct roles and labels (the stack is a listbox
  with multi-select semantics, the file list a tree).
- **Must**: status never conveyed by colour alone (add/delete, signature,
  outdated, viewed).
- **Should**: respects reduced-motion; no motion required to understand
  state.

## 10. Untrusted content

Everything from the repository may be hostile: commit subjects, bodies,
author names, file names, file contents.

- **Must**: rendered as plain text, never as HTML or Markdown links.
- **Must**: long or weird values truncate safely (no layout break from a
  500-character subject or a path with no separators).
- **Should**: invisible and look-alike characters (bidi controls,
  zero-width characters) are rendered visibly in code and in names.
- **Could**: commit author/committer identities are presented as claims,
  visually distinct from verified data such as a good signature.

## 11. Constraints for the design

- Implemented in React + TypeScript + Tailwind CSS, diffs rendered with
  `react-diff-view`. Designs should be expressible with Tailwind utilities
  and a small set of design tokens (colours, type scale, spacing, radii);
  no dependency on a heavy component library.
- Served locally from the Go binary; no web fonts or assets from the
  network. Use system font stacks or fonts small enough to embed.
- Single page; state in the URL (review, view, file, layout) so reload
  works.

## 12. Design deliverables

Screens/states to design, using the sample data below. The designs are in
`open-design/`; open `index.html` there for the list of screens.

1. Main review: multi-commit view selected, unified layout, a few inline
   comments, one other-view comment shown inline (collapsed) and one at a
   file header, one file collapsed as viewed. Light and dark.
2. Single-commit view with commit details expanded, split layout.
3. Uncommitted view (staged + unstaged) with untracked files.
4. Stack interactions: hover, single select, range select, disabled empty
   layer, greyed out-of-scope history, new-commit marker.
5. Inline comment composer (new, editing) and a multi-line comment.
6. Review panel with comments across four views, an outdated comment, prompt
   preview, Copy confirmation, Submit/Approve.
7. Approve with notes: button state and preview with the approval framing.
8. End states: changes requested (with prompt and Copy), approved, approved
   with notes (with prompt and Copy).
9. Live update banner ("This view changed"), client-disconnected banner,
   and service-unreachable banner.
10. Empty states: nothing to review; empty commit.
11. Keyboard shortcut overlay.
12. Review list (home page) with open, disconnected and finished reviews
    from two repositories, one from a trusted host client and one from an
    agent container.
13. Design tokens: colour (both themes), type scale, spacing, radii, diff
    colours.
14. Added during design, from requirements elsewhere: the "selection no
    longer exists" banner and stacked banners (5.8), a view not loaded
    while the client is disconnected (5.9), loading skeletons and a Git
    error (5.9), attention states: the `.gitattributes` warning, a bidi
    badge with gutter marker, control-character badges in a commit subject
    (5.1, 10), the empty review list (5.10) and the sign-in page
    (PLAN.md §4.1).

### Sample data

Repository `~/src/payments-api`, branch `agent/oauth-refresh`, invoked as
`llmvet main..`. Base `9f8e7d6`.

| SHA | Subject | Files | +/− |
|---|---|---|---|
| `e4f5a6b` (HEAD) | Add token refresh tests | `internal/auth/refresh_test.go` | +120 −0 |
| `c3d4e5f` | Validate token expiry before refresh | `internal/auth/token.go`, `internal/auth/errors.go` | +34 −9 |
| `b2c3d4e` | fix | `internal/auth/callback.go` | +3 −3 |
| `a1b2c3d` | Add OAuth callback handler | `internal/auth/callback.go`, `cmd/server/routes.go`, `go.mod`, `go.sum` | +88 −4 |

Uncommitted: Staged `docs/auth.md` (+12 −2); Unstaged
`internal/auth/token.go` (+5 −1) and untracked `scratch/notes.txt` (+20).
Author of all commits: `Claude <agent@sandbox.invalid>`; three signed (good),
`b2c3d4e` unsigned.

Added during design, and canonical in `open-design/review-data.js`: an
untracked symlink `scratch/current → ../docs/auth.md` and an untracked
binary `scratch/diagram.png` (48 KB) in Unstaged; a new commit `f6a7b8c`
"Handle refresh errors" arriving during the review; the review's comments
and overall comment; and the review list rows.

## 13. Out of scope for this step

- Sending reviews to the agent directly and receiving replies (the
  long-running service in VISION.md); design should not preclude a future
  threaded reply under each comment.
- Review rounds: carrying comments from one review into the next review of
  the same branch. (Within one review, comments persist across reloads and
  service restarts.)
- Reviewing unchanged files / arbitrary paths.
- Editing files or rewriting history from the UI.
- Compatibility with the existing harness integrations (pi/oh-my-pi
  extensions, agent skill, MCP). They aren't a constraint on this design and
  may be updated or replaced later.

## 14. Decisions

- Stack order: newest at the top.
- Range notation: the UI writes a run of commits as `a1b2c3d–e4f5a6b
  (4 commits)`, inclusive of both ends; the prompt uses the exact Git
  range `a1b2c3d^..e4f5a6b` so the agent can't misread it.
- Comments from other views appear inline in the current view when the
  same file is shown, placed by translating their line through a line diff
  between file versions, never by matching line content (3.3).
- Approving with comments is allowed; they're delivered as notes, printed
  to stdout with the approval framing (3.4, 6).
- The existing harness integrations don't constrain the output format (13).
- Views never span commits and uncommitted layers; "All commits" and
  "Uncommitted" are the widest views.
- Default view on open: with a range, all commits in the range (or
  Uncommitted when the range has no commits); without a range,
  Uncommitted (or the newest commit when nothing is uncommitted). Details
  in PLAN.md §8.2.
