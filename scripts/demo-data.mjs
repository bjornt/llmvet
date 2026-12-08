// Converts open-design/review-data.js, the canonical sample data, into the
// JSON the daemon's --demo review serves: internal/daemon/demo.json.
//
//   node scripts/demo-data.mjs
//
// The sample's commits get full 40-character ids (the short id repeated
// in a fixed pattern, like the prototype's c3d4e5f9a8b7c6d…), and each
// diff's lines get their line numbers, so the result is shaped like what a
// client sends. Blobs are built in Go from the lines shown.
import { readFileSync, writeFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
globalThis.window = {};
eval(readFileSync(resolve(here, "../open-design/review-data.js"), "utf8"));
const D = window.LLMVET_DATA;

const alphabet = "0123456789abcdef";
function fullId(short) {
  let out = short;
  while (out.length < 40) out += alphabet;
  return out.slice(0, 40);
}

// Each hunk's lines carry the file's side numbers; a context or added line
// has a new number, a context or removed line an old one.
function numbered(h) {
  let o = h.o, n = h.n;
  const lines = [];
  for (const raw of h.lines) {
    const mark = raw[0];
    const text = raw.slice(1).replace(/[⟦⟧]/g, "");
    if (mark === "+") lines.push({ type: "insert", old: null, new: n++, content: text });
    else if (mark === "-") lines.push({ type: "delete", old: o++, new: null, content: text });
    else lines.push({ type: "context", old: o++, new: n++, content: text });
  }
  return { ...h, lines };
}

function viewFiles(files) {
  return files.map((f) => ({
    path: f.path,
    status: { M: "modified", A: "added", L: "added", B: "added" }[f.status],
    kind: f.kind === "symlink" ? "symlink" : f.kind === "binary" ? "binary" : "text",
    untracked: !!f.untracked,
    target: f.target,
    size: f.size,
    hunks: f.hunks.map(numbered),
  }));
}

const commits = D.commits.map((c) => ({
  sha: fullId(c.sha),
  short: c.sha,
  subject: c.subject,
  signature: { status: c.signed },
}));

const out = {
  repo: { name: "payments-api", toplevel: "/work/payments-api", branch: "agent/oauth-refresh" },
  commits,
  views: Object.fromEntries(
    Object.entries(D.VIEW_FILES).map(([view, files]) => [view, viewFiles(files)]),
  ),
  overall: D.overall,
  comments: D.comments.map((c) => ({
    view: c.view,
    path: c.file,
    side: c.side,
    line: c.line,
    end: c.end,
    anchor: c.code,
    body: c.body,
    outdated: !!c.outdated,
  })),
};

const target = resolve(here, "../internal/daemon/demo.json");
writeFileSync(target, JSON.stringify(out, null, 1) + "\n");
console.log(`wrote ${target}`);
