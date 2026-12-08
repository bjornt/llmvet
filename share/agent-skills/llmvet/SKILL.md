---
name: llmvet
description: Run a human code review of the current changes with llmvet and act on the reviewer's decision (comments to address, approval with or without notes, or discard)
---

## What I do

llmvet is a local code-review tool. The agent's changes are shown in a web UI where a human leaves inline comments. The reviewer then submits the comments, approves the changes (optionally with notes), or discards the review. The llmvet command line is a client: it needs the llmvet service to be running already.

## Workflow

1. Check nothing: `llmvet` must be on the PATH and the llmvet service must be running on this host (`llmvet serve`, or the systemd user socket unit `llmvet.socket`). From a container, mount the service's sandbox socket and set `LLMVET_SERVER` to it. Do not start a server, bind a port or open a browser yourself.
2. Run `llmvet --json` — it reviews the uncommitted changes and **blocks** until the reviewer finishes. If it fails (exit 1, nothing on stdout), its stderr explains why; for `llmvet: no llmvet service at ...` tell the user to start the service (`systemctl --user enable --now llmvet.socket` or `llmvet serve`) and stop. For any other error, print it and stop. Do not search for the binary.
3. Meanwhile, stderr prints one line, `llmvet: review <id> open at <url>`: show the URL to the user so they know where to review.
4. When the command finishes, stdout holds one JSON object:

   ```json
   {"decision":"submit|approve|discard","review_id":"…","url":"…","scope":{…},"text":"<the reviewer's prompt>","overall":…,"comments":[…]}
   ```

   Read the `decision` field and follow it. Do not infer the outcome from the exit code or from stdout being non-empty:

   - **`submit`**: the reviewer left comments to address. Take the `text` field as the review result and address every comment in it. Each block has the format:
     ```
     The reviewer left the following comments on your changes. Address each one, then re-run the review.

     Review of <range> on branch <branch> (HEAD <sha>, base <sha>).

     <view>: <file>:<line> (<added, removed or unchanged lines>)
         <the commented lines, up to five>
     > <comment body>
     ```
     Comments are ordered by view (uncommitted layers, then commits), then file and line; a range is `<file>:<start>-<end>`. Then offer to re-run the review.
   - **`approve`**: no changes are required. If `text` is empty, the diff was approved outright: report the approval and do nothing else. If `text` is non-empty, the reviewer approved **with notes**: report it as an approval, read the notes to the user, and never treat them as requested changes.
   - **`discard`**: the reviewer discarded the review (for example they closed it without deciding). Report that and make no changes.

5. If stdout is not a JSON object with one of these `decision` values, the installed llmvet is too old for this skill: tell the user to upgrade llmvet and stop.

## When to use me

  * When the user explicitly triggers this skill (e.g., via /llmvet).
  * When the user asks to "review changes," "run llmvet," or requests a human-in-the-loop review. Do not use this skill for non-review tasks.
