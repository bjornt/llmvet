/* llmvet review prototype. Static data, real interactions.
 * Repository content is always inserted with textContent (never innerHTML). */
(function () {
  const D = window.LLMVET_DATA;
  const $ = (s, r = document) => r.querySelector(s);

  /* ─── helpers ─── */
  function el(tag, attrs, ...kids) {
    const n = document.createElement(tag);
    if (attrs) for (const [k, v] of Object.entries(attrs)) {
      if (v == null || v === false) continue;
      if (k === "class") n.className = v;
      else if (k === "text") n.textContent = v;
      else if (k.startsWith("on")) n.addEventListener(k.slice(2), v);
      else n.setAttribute(k, v === true ? "" : v);
    }
    for (const k of kids.flat()) if (k != null && k !== false) n.append(k instanceof Node ? k : document.createTextNode(String(k)));
    return n;
  }
  function icon(name, cls = "i sm") {
    const s = document.createElementNS("http://www.w3.org/2000/svg", "svg");
    s.setAttribute("class", cls); s.setAttribute("aria-hidden", "true");
    const u = document.createElementNS("http://www.w3.org/2000/svg", "use");
    u.setAttribute("href", "#i-" + name); s.append(u); return s;
  }
  const INVIS = /([​-‏‪-‮⁦-⁩﻿])/;
  const INVIS_NAME = { "200B": "ZERO WIDTH SPACE", "200C": "ZERO WIDTH NON-JOINER", "200D": "ZERO WIDTH JOINER", "200E": "LEFT-TO-RIGHT MARK", "200F": "RIGHT-TO-LEFT MARK", "202A": "LEFT-TO-RIGHT EMBEDDING", "202B": "RIGHT-TO-LEFT EMBEDDING", "202C": "POP DIRECTIONAL FORMATTING", "202D": "LEFT-TO-RIGHT OVERRIDE", "202E": "RIGHT-TO-LEFT OVERRIDE", "2066": "LEFT-TO-RIGHT ISOLATE", "2067": "RIGHT-TO-LEFT ISOLATE", "2068": "FIRST STRONG ISOLATE", "2069": "POP DIRECTIONAL ISOLATE", "FEFF": "ZERO WIDTH NO-BREAK SPACE" };
  /* Untrusted text → fragment; invisible/bidi controls become visible badges. */
  function safe(str) {
    const f = document.createDocumentFragment();
    for (const part of String(str).split(INVIS)) {
      if (!part) continue;
      if (INVIS.test(part) && part.length === 1) {
        const cp = part.codePointAt(0).toString(16).toUpperCase().padStart(4, "0");
        f.append(el("span", { class: "bidi", title: `U+${cp} ${INVIS_NAME[cp] || ""} (invisible control character, shown for safety)`, text: "U+" + cp }));
      } else f.append(document.createTextNode(part));
    }
    return f;
  }
  function pathEl(p, cls = "path") {
    const i = p.lastIndexOf("/");
    return el("span", { class: cls, title: p },
      i >= 0 ? el("span", { class: "dir" }, safe(p.slice(0, i + 1))) : null,
      el("span", { class: "base" }, safe(p.slice(i + 1))));
  }
  function toast(msg) {
    const t = $("#toast"); t.textContent = msg; t.hidden = false;
    clearTimeout(toast.h); toast.h = setTimeout(() => (t.hidden = true), 1800);
  }
  const MINUS = "−";

  /* ─── Go highlighting ─── */
  const KW = new Set("break case chan const continue default defer else fallthrough for func go goto if import interface map package range return select struct switch type var nil true false iota module require".split(" "));
  const TY = new Set("string int int64 bool error any byte rune float64 uint".split(" "));
  function tokenize(s) {
    const out = []; let i = 0;
    const push = (e, cls) => { out.push({ s: i, e, cls }); i = e; };
    while (i < s.length) {
      const c = s[i], rest = s.slice(i); let m;
      if (rest.startsWith("//")) { push(s.length, "t-cmt"); continue; }
      if (c === '"' || c === "'") { let j = i + 1; while (j < s.length && s[j] !== c) { if (s[j] === "\\") j++; j++; } push(Math.min(j + 1, s.length), "t-str"); continue; }
      if (c === "`") { let j = s.indexOf("`", i + 1); push(j < 0 ? s.length : j + 1, "t-str"); continue; }
      if ((m = rest.match(/^\d[\d_.]*/)) && !/\w/.test(s[i - 1] || "")) { push(i + m[0].length, "t-num"); continue; }
      if ((m = rest.match(/^[A-Za-z_]\w*/))) {
        const w = m[0], e = i + w.length, prev = s[i - 1] || "";
        let cls = null;
        if (KW.has(w)) cls = "t-kw";
        else if (TY.has(w) || ((prev === "*" || prev === "&" || prev === "]") && /^[A-Z]/.test(w))) cls = "t-ty";
        else if (s[e] === "(") cls = "t-fn";
        push(e, cls); continue;
      }
      push(i + 1, null);
    }
    return out;
  }
  function code(raw, kind, highlight) {
    let text = "", words = [], open = -1;
    for (const ch of raw) {
      if (ch === "⟦") open = text.length;
      else if (ch === "⟧") words.push([open, text.length]);
      else text += ch;
    }
    const toks = highlight ? tokenize(text) : [{ s: 0, e: text.length, cls: null }];
    const cuts = new Set([0, text.length]);
    toks.forEach(t => { cuts.add(t.s); cuts.add(t.e); });
    words.forEach(w => { cuts.add(w[0]); cuts.add(w[1]); });
    const pts = [...cuts].sort((a, b) => a - b);
    const f = document.createDocumentFragment();
    for (let k = 0; k < pts.length - 1; k++) {
      const a = pts[k], b = pts[k + 1]; if (a === b) continue;
      const tk = toks.find(t => a >= t.s && a < t.e);
      const inWord = kind !== "ctx" && words.some(w => a >= w[0] && b <= w[1]);
      const cls = [tk && tk.cls, inWord && (kind === "add" ? "word-add" : "word-del")].filter(Boolean).join(" ");
      const frag = safe(text.slice(a, b));
      f.append(cls ? el("span", { class: cls }, frag) : frag);
    }
    return f;
  }
  const plain = s => s.replace(/[⟦⟧]/g, "");

  /* ─── model ─── */
  const stackRows = [
    { id: "unstaged", group: "unc", name: "Unstaged", add: 25, del: 1, files: 2, comments: 2, untracked: 1 },
    { id: "staged", group: "unc", name: "Staged", add: 12, del: 2, files: 1, comments: 1 },
    ...D.commits.map(c => ({ ...c, id: c.sha, group: "com", comments: c.comments || 0 })),
  ];
  const commitFiles = { e4f5a6b: ["refresh_test.go"], c3d4e5f: ["token.go", "errors.go"], b2c3d4e: ["callback.go"], a1b2c3d: ["callback.go", "routes.go", "go.mod", "go.sum"] };
  const MODELLED = { a: 2, b: 5 };

  const S = {
    layout: "unified", hideWs: false, showOther: true,
    sel: { a: 2, b: 5 }, anchor: 2, focus: 2,
    viewed: new Set(["cmd/server/routes.go"]),
    collapsed: new Set(["cmd/server/routes.go"]),
    openOther: new Set(), openHeader: new Set(),
    composer: null, activeFile: null, theme: null,
    comments: D.comments.map(c => ({ ...c })),
  };
  // Resolve text anchors to line numbers on the new side.
  for (const c of S.comments) {
    if (!c.match) continue;
    const f = D.files.find(f => f.path === c.file);
    for (const h of f.hunks) {
      let n = h.n;
      for (const l of h.lines) { if (l[0] !== "-" && plain(l).includes(c.match)) c.line = n; if (l[0] !== "-") n++; }
    }
  }
  const isModelled = () => S.sel.a === MODELLED.a && S.sel.b === MODELLED.b;
  const ownComments = () => S.comments.filter(c => c.view === "range");

  /* ─── view naming ─── */
  function viewInfo() {
    const rows = stackRows.slice(S.sel.a, S.sel.b + 1);
    const g = rows[0].group;
    if (g === "unc") {
      if (rows.length === 2) return { name: "Uncommitted", mono: false, files: 3, add: 37, del: 3, desc: "Staged and unstaged changes against HEAD, including 1 untracked file" };
      const r = rows[0];
      return { name: r.name, mono: false, files: r.files, add: r.add, del: r.del, desc: r.id === "unstaged" ? "Unstaged changes, including 1 untracked file" : "Staged changes (HEAD → index)" };
    }
    const newest = rows[0], oldest = rows[rows.length - 1];
    const files = new Set(rows.flatMap(r => commitFiles[r.sha])).size;
    const add = rows.reduce((s, r) => s + r.add, 0), del = rows.reduce((s, r) => s + r.del, 0);
    if (rows.length === 1) return { name: newest.sha, sub: newest.subject, mono: true, files, add, del, desc: `Commit ${newest.sha} compared with its first parent` };
    return { name: `${oldest.sha}–${newest.sha}`, sub: `(${rows.length} commits)`, mono: true, files, add, del, desc: `${rows.length} commits ${oldest.sha}–${newest.sha}; uncommitted changes not included` };
  }

  /* ─── header: warnings ─── */
  function renderWarnings() {
    const pop = $("#warnPop"); pop.textContent = "";
    const items = [
      { t: "New dependency", d: ["golang.org/x/oauth2 v0.24.0 added in go.mod; go.sum changed"], go: () => scrollToFile("go.mod") },
      { t: "Hidden character in a test", d: ["‮ (right-to-left override) in internal/auth/refresh_test.go:73"], go: () => scrollToLine("internal/auth/refresh_test.go", 73) },
      { t: "Unsigned commit", d: ["b2c3d4e “fix” has no signature"], go: () => select(4, 4) },
    ];
    for (const it of items) pop.append(el("button", { class: "pop-item", role: "menuitem", onclick: () => { closeWarn(); it.go(); } }, icon("warn"), el("span", null, el("b", { text: it.t }), safe(it.d[0]))));
  }
  function closeWarn() { $("#warnPop").hidden = true; $("#warnBtn").setAttribute("aria-expanded", "false"); }
  $("#warnBtn").addEventListener("click", e => {
    e.stopPropagation(); const p = $("#warnPop"); p.hidden = !p.hidden; $("#warnBtn").setAttribute("aria-expanded", String(!p.hidden));
  });
  document.addEventListener("click", e => { if (!e.target.closest(".warnings")) closeWarn(); });

  /* ─── stack ─── */
  function sigIcon(r) {
    return r.signed === "good"
      ? el("span", { class: "sig good", title: "Signature: good", "aria-label": "Signed, good signature" }, icon("sig"))
      : el("span", { class: "sig", title: "Unsigned", "aria-label": "Unsigned" }, icon("nosig"));
  }
  function ccount(n, label) {
    return n ? el("span", { class: "ccount", title: label || `${n} comment${n > 1 ? "s" : ""}` }, icon("comment"), String(n)) : el("span");
  }
  function stackRow(r, i) {
    const sel = i >= S.sel.a && i <= S.sel.b;
    const cls = ["srow", r.group === "unc" ? "layer" : "commit", i === 0 && "first", sel && "sel", sel && i === S.sel.a && "sel-first", sel && i === S.sel.b && "sel-last"].filter(Boolean).join(" ");
    const row = el("div", { class: cls, role: "option", id: "row-" + r.id, "aria-selected": String(sel), tabindex: i === S.focus ? "0" : "-1", "data-od-id": "stack-row-" + r.id,
      onclick: e => clickRow(i, e.shiftKey) },
      el("span", { class: "rail" }, el("i")));
    if (r.group === "unc") {
      row.append(el("span", { class: "name", text: r.name }),
        el("span", { class: "stats" }, el("span", { class: "add-n", text: "+" + r.add }), el("span", { class: "del-n", text: MINUS + r.del })),
        ccount(r.comments));
    } else {
      row.title = r.subject;
      row.append(el("span", { class: "sha", text: r.sha }), el("span", { class: "subj" }, safe(r.subject)), el("span", { class: "time", text: r.time }), sigIcon(r), ccount(r.comments));
    }
    return row;
  }
  function renderStack() {
    const st = $("#stack"); st.textContent = "";
    const multi = S.sel.b > S.sel.a;
    const build = (from, to) => {
      const out = []; let band = null;
      for (let i = from; i <= to; i++) {
        const row = stackRow(stackRows[i], i);
        if (multi && i >= S.sel.a && i <= S.sel.b) {
          if (!band) { band = el("div", { class: "band", "data-od-id": "selection-band" }); out.push(band); }
          band.append(row);
        } else out.push(row);
      }
      return out;
    };
    const vc = multi && isModelled() ? ownComments().length : 0;
    st.append(...build(0, 1),
      el("div", { class: "marker", "data-od-id": "head-marker" }, el("span", { class: "rail" }), el("span", { class: "tag", text: "HEAD" }), el("hr"),
        vc ? el("span", { class: "vtag", title: `${vc} comments in the selected view` }, icon("comment"), `${vc} in view`) : el("span")),
      ...build(2, 5),
      el("div", { class: "marker base", "data-od-id": "base-marker" }, el("span", { class: "rail" }, el("i")), el("span", { class: "tag", text: "base 9f8e7d6" }), el("hr"), el("span", { text: "not reviewed" })),
      el("button", { class: "earlier", onclick: () => toast("Earlier commits load from the repository") }, icon("chev-d"), "Show earlier commits"));
  }
  function clickRow(i, shift) {
    const g = stackRows[i].group;
    if (shift && stackRows[S.anchor].group === g) select(Math.min(S.anchor, i), Math.max(S.anchor, i), true);
    else { S.anchor = i; select(i, i); }
    S.focus = i;
  }
  function select(a, b, keepAnchor) {
    S.sel = { a, b }; if (!keepAnchor) S.anchor = a; S.focus = a;
    renderAll(true);
  }
  $("#stack").addEventListener("keydown", e => {
    const g = stackRows[S.focus].group;
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      const n = Math.max(0, Math.min(stackRows.length - 1, S.focus + (e.key === "ArrowDown" ? 1 : -1)));
      if (e.shiftKey) {
        if (stackRows[n].group !== g) return;
        S.focus = n; S.sel = { a: Math.min(S.anchor, n), b: Math.max(S.anchor, n) }; renderAll(true);
      } else { S.focus = n; renderStack(); }
      $("#row-" + stackRows[S.focus].id).focus();
    } else if (e.key === "Enter") { if (S.sel.a === S.sel.b || S.focus < S.sel.a || S.focus > S.sel.b) select(S.focus, S.focus); }
  });
  document.querySelectorAll("[data-group]").forEach(b => b.addEventListener("click", () => b.dataset.group === "unc" ? select(0, 1) : select(2, 5)));

  /* ─── view bar ─── */
  function renderViewbar() {
    const v = viewInfo(), vn = $("#vname"); vn.textContent = "";
    vn.append(el("span", { class: v.mono ? "range" : "strong", text: v.name }));
    if (v.sub) vn.append(el("span", { class: "n" }, safe(v.sub)));
    vn.append(el("span", { class: "dotsep", text: "·" }), el("span", { text: `${v.files} file${v.files === 1 ? "" : "s"}` }),
      el("span", { class: "add-n", text: "+" + v.add }), el("span", { class: "del-n", text: MINUS + v.del }));
    const n = isModelled() ? ownComments().length : 0;
    $("#vdesc").textContent = v.desc + (n ? ` · ${n} comments in this view` : "");
    document.title = `${v.name} · payments-api · llmvet`;
  }

  /* ─── commits in view ─── */
  function renderCommitList() {
    const box = $("#clist"); box.textContent = "";
    const rows = stackRows.slice(S.sel.a, S.sel.b + 1);
    if (rows.length < 2 || rows[0].group !== "com") return;
    const wrap = el("div", { class: "clist", "data-od-id": "commits-in-view" },
      el("div", { class: "clist-head" }, el("span", { class: "label", text: "Commits in this view" }), el("span", { class: "mono muted", text: String(rows.length) }), el("span", { class: "hint", text: "Select one to narrow the view" })));
    rows.forEach((r, k) => wrap.append(el("button", { class: "crow", "data-od-id": "commit-row-" + r.sha, onclick: () => select(S.sel.a + k, S.sel.a + k), title: r.subject },
      el("span", { class: "sha", text: r.sha }), el("span", { class: "subj" }, safe(r.subject)),
      el("span", { class: "author", title: "Claimed author (from commit metadata, not verified)" }, safe("Claude <agent@sandbox.invalid>")),
      el("span", { class: "st" }, el("span", { class: "add-n", text: "+" + r.add }), " ", el("span", { class: "del-n", text: MINUS + r.del })),
      r.signed === "good" ? el("span", { class: "sigtag" }, icon("sig"), "Signed") : el("span", { class: "sigtag none" }, icon("nosig"), "Unsigned"),
      el("span", { class: "cc" }, ccount(r.comments)),
      el("span", { class: "t", text: r.time + " ago" }))));
    box.append(wrap);
  }

  /* ─── file tree ─── */
  function fileStats(f) { let a = 0, d = 0; f.hunks.forEach(h => h.lines.forEach(l => { if (l[0] === "+") a++; else if (l[0] === "-") d++; })); return { a, d }; }
  function renderTree() {
    const t = $("#tree"); t.textContent = "";
    const q = $("#filterInput").value.trim().toLowerCase();
    if (!isModelled()) { t.append(el("div", { class: "muted", style: "padding:8px 12px;font-size:var(--text-xs)", text: "Files for this view aren't modelled in the prototype." })); renderProgress(); return; }
    let lastDir = null;
    for (const f of D.files) {
      if (q && !f.path.toLowerCase().includes(q)) continue;
      const i = f.path.lastIndexOf("/"), dir = i >= 0 ? f.path.slice(0, i) : "";
      if (dir && dir !== lastDir) t.append(el("div", { class: "trow dir", role: "treeitem", "aria-expanded": "true" }, icon("chev-d"), el("span", { class: "fname" }, safe(dir + "/"))));
      lastDir = dir;
      const st = fileStats(f), own = ownComments().filter(c => c.file === f.path).length;
      const other = S.comments.filter(c => c.view !== "range" && c.file === f.path).length;
      const viewed = S.viewed.has(f.path);
      t.append(el("button", { class: "trow" + (viewed ? " viewed" : "") + (S.activeFile === f.path ? " active" : ""), role: "treeitem", style: dir ? "padding-left:18px" : null, "data-path": f.path, "data-od-id": "tree-" + f.path.replace(/[^\w]+/g, "-"), onclick: () => scrollToFile(f.path), title: f.path },
        viewed ? el("span", { class: "vcheck", title: "Viewed", "aria-label": "Viewed" }, icon("check")) : el("span"),
        el("span", { class: "status " + f.status, title: { A: "Added", M: "Modified", D: "Deleted" }[f.status], text: f.status }),
        el("span", { class: "fname" }, safe(f.path.slice(i + 1))),
        el("span", { class: "meta" }, own ? ccount(own) : null, other ? el("span", { class: "other", title: `${other} in other views`, text: `+${other}` }) : null),
        el("span", { class: "meta" }, el("span", { class: "add-n", text: "+" + st.a }), el("span", { class: "del-n", text: MINUS + st.d }))));
    }
    renderProgress();
  }
  function renderProgress() {
    const p = $("#progress"); p.textContent = "";
    if (!isModelled()) return;
    const n = D.files.filter(f => S.viewed.has(f.path)).length, tot = D.files.length;
    p.append(el("span", { class: "bar", role: "progressbar", "aria-valuemin": "0", "aria-valuemax": String(tot), "aria-valuenow": String(n), "aria-label": "Files viewed" }, el("b", { style: `width:${(n / tot) * 100}%` })), `${n}/${tot} viewed`);
  }
  $("#filterInput").addEventListener("input", renderTree);

  /* ─── diff ─── */
  function prepLines(h) {
    let ls = h.lines.slice();
    if (S.hideWs) {
      const out = [];
      for (let k = 0; k < ls.length; k++) {
        const a = ls[k], b = ls[k + 1];
        if (a[0] === "-" && b && b[0] === "+" && plain(a.slice(1)).replace(/\s+/g, "") === plain(b.slice(1)).replace(/\s+/g, "")) { out.push(" " + plain(b.slice(1))); k++; }
        else out.push(a);
      }
      ls = out;
    }
    let o = h.o, n = h.n;
    return ls.map(l => {
      const t = l[0] === "+" ? "add" : l[0] === "-" ? "del" : "ctx";
      const r = { t, text: l.slice(1), o: t !== "add" ? o : null, n: t !== "del" ? n : null };
      if (t !== "add") o++; if (t !== "del") n++;
      return r;
    });
  }
  function hunkCounts(h) { let oc = 0, nc = 0; h.lines.forEach(l => { if (l[0] !== "+") oc++; if (l[0] !== "-") nc++; }); return `@@ -${h.o},${oc} +${h.n},${nc} @@`; }
  function addBtn(file, side, line) {
    return el("button", { class: "addc", tabindex: "-1", "aria-label": `Comment on ${side === "new" ? "new" : "old"} line ${line}`, title: "Comment (c)",
      onclick: e => { e.stopPropagation(); openComposer({ file, side, line }); } }, icon("plus"));
  }
  function threadsFor(file, side, line) {
    const own = ownComments().filter(c => c.file === file && c.side === side && c.line === line);
    const others = S.showOther ? S.comments.filter(c => c.view !== "range" && c.inline && c.file === file && c.side === side && c.line === line) : [];
    const comp = S.composer && S.composer.file === file && S.composer.side === side && S.composer.line === line && !S.composer.editId;
    if (!own.length && !others.length && !comp) return null;
    const th = el("div", { class: "cthread" });
    others.forEach(c => th.append(otherComment(c)));
    own.forEach(c => th.append(S.composer && S.composer.editId === c.id ? composer(c) : ownComment(c)));
    if (comp) th.append(composer());
    return th;
  }
  function bodyFrag(s) { // `code` spans in the reviewer's own text; still text-only
    const f = document.createDocumentFragment();
    s.split(/(`[^`]+`)/).forEach(p => f.append(p.startsWith("`") && p.endsWith("`") && p.length > 2 ? el("code", { text: p.slice(1, -1) }) : document.createTextNode(p)));
    return f;
  }
  function ownComment(c) {
    return el("div", { class: "comment", id: "cm-" + c.id, "data-cid": c.id, "data-od-id": "comment-" + c.id },
      el("div", { class: "chead" }, el("span", { class: "who", text: "You" }), el("span", { text: c.age === "now" ? "just now" : c.age + " ago" }), el("span", { class: "loc", text: `line ${c.line}` }),
        el("span", { class: "acts" },
          el("button", { class: "btn quiet", onclick: () => openComposer({ file: c.file, side: c.side, line: c.line, editId: c.id }) }, icon("pencil"), "Edit"),
          el("button", { class: "btn quiet danger", onclick: () => { S.comments = S.comments.filter(x => x.id !== c.id); renderAll(); toast("Comment deleted"); } }, icon("trash"), "Delete"))),
      el("div", { class: "cbody" }, bodyFrag(c.body)));
  }
  function otherComment(c, forceOpen) {
    const open = forceOpen || S.openOther.has(c.id);
    const viewRow = { "b2c3d4e": 4, Staged: 1, Unstaged: 0 }[c.view];
    const isSha = /^[0-9a-f]{7}$/.test(c.view);
    const box = el("div", { class: "ocomment" + (open ? " open" : ""), id: "cm-" + c.id, "data-cid": c.id, "data-od-id": "other-comment-" + c.id },
      el("div", { class: "orow" },
        el("button", { class: "otog", "aria-expanded": String(open), onclick: () => { S.openOther.has(c.id) ? S.openOther.delete(c.id) : S.openOther.add(c.id); renderAll(); } },
          el("span", { class: "chev" }, icon("chev")),
          el("span", { class: isSha ? "chip" : "chip ui", title: "Written in view " + c.view, text: c.view }),
          el("span", { class: "who", text: "You · " + c.age + " ago" }),
          el("span", { class: "preview" }, bodyFrag(c.body))),
        el("button", { class: "goto", onclick: () => { select(viewRow, viewRow); toast(`Switched to ${c.view}`); } }, "Go to view", icon("arrow"))),
      el("div", { class: "obody" }, bodyFrag(c.body),
        el("span", { class: "ometa" }, `Written on ${c.file.split("/").pop()}:${c.line} in ${c.view}` + (c.reason ? ` · ${c.reason}` : " · placed here by line translation") + ". Edit it in its own view.")));
    return box;
  }
  function composer(edit) {
    const ta = el("textarea", { placeholder: "Leave a comment for the agent…", "aria-label": "Comment" });
    if (edit) ta.value = edit.body;
    const save = () => {
      const v = ta.value.trim(); if (!v) return;
      if (edit) edit.body = v;
      else S.comments.push({ id: "n" + Date.now(), view: "range", file: S.composer.file, side: S.composer.side, line: S.composer.line, body: v, age: "now" });
      S.composer = null; renderAll();
    };
    const cancel = () => { if (ta.value.trim() && ta.value !== (edit && edit.body) && !confirm("Discard this comment?")) return; S.composer = null; renderAll(); };
    ta.addEventListener("keydown", e => {
      if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) { e.preventDefault(); save(); }
      if (e.key === "Escape") { e.preventDefault(); cancel(); }
    });
    setTimeout(() => ta.focus({ preventScroll: true }), 0);
    return el("div", { class: "composer", "data-od-id": "comment-composer" }, ta,
      el("div", { class: "cfoot" }, el("span", { class: "kbd", text: "⌘↵" }), "save", el("span", { class: "kbd", text: "Esc" }), "cancel", el("span", { class: "spacer" }),
        el("button", { class: "btn sm", onclick: cancel }, "Cancel"),
        el("button", { class: "btn btn-primary sm", onclick: save }, edit ? "Save" : "Comment")));
  }
  function openComposer(c) { S.composer = c; renderAll(); }

  function renderUnified(f, body, hl) {
    for (const h of f.hunks) {
      body.append(hunkRow(h));
      for (const r of prepLines(h)) {
        const side = r.t === "del" ? "old" : "new", line = r.t === "del" ? r.o : r.n;
        const row = el("div", { class: `ln ${r.t}` + (hl.has(side + line) ? " hl" : ""), "data-line": side + line },
          el("span", { class: "no" }, r.o ?? ""),
          el("span", { class: "no" }, r.n ?? "", addBtn(f.path, side, line)),
          el("span", { class: "sg", "aria-hidden": "true", text: r.t === "add" ? "+" : r.t === "del" ? MINUS : " " }),
          el("span", { class: "code" }, r.t === "add" ? el("span", { class: "sr", text: "added: " }) : r.t === "del" ? el("span", { class: "sr", text: "removed: " }) : null, code(r.text, r.t, f.path.endsWith(".go"))));
        body.append(row);
        const th = threadsFor(f.path, side, line); if (th) body.append(th);
      }
    }
  }
  function renderSplit(f, body, hl) {
    body.classList.add("split");
    const cell = (r, k) => {
      if (!r) return [el("span", { class: "no c-empty" }), el("span", { class: "sg c-empty" }), el("span", { class: "code c-empty" })];
      const kind = r.t === "ctx" ? "" : r.t === "add" ? "c-add" : "c-del";
      const side = k === "L" ? "old" : "new", line = k === "L" ? r.o : r.n;
      return [el("span", { class: `no ${kind} ${k === "L" ? "left" : ""}` }, line ?? "", addBtn(f.path, side, line)),
        el("span", { class: `sg ${kind}`, "aria-hidden": "true", text: r.t === "add" ? "+" : r.t === "del" ? MINUS : " " }),
        el("span", { class: `code ${kind}` }, code(r.text, r.t, f.path.endsWith(".go")))];
    };
    for (const h of f.hunks) {
      body.append(hunkRow(h));
      const ls = prepLines(h);
      for (let k = 0; k < ls.length;) {
        let L = [], R = [];
        if (ls[k].t === "ctx") { L = [ls[k]]; R = [ls[k]]; k++; }
        else { while (k < ls.length && ls[k].t === "del") L.push(ls[k++]); while (k < ls.length && ls[k].t === "add") R.push(ls[k++]); }
        for (let j = 0; j < Math.max(L.length, R.length); j++) {
          const l = L[j], r = R[j];
          body.append(el("div", { class: "ln" + ((r && hl.has("new" + r.n)) ? " hl" : ""), "data-line": r ? "new" + r.n : "old" + l.o }, ...cell(l, "L"), ...cell(r, "R")));
          const th1 = l && l.t === "del" ? threadsFor(f.path, "old", l.o) : null; if (th1) body.append(th1);
          const th2 = r ? threadsFor(f.path, "new", r.n) : null; if (th2) body.append(th2);
        }
      }
    }
  }
  function hunkRow(h) {
    const hidden = h.o > 1 ? h.o - 1 : 0;
    return el("div", { class: "hunk" },
      el("span", { class: "exp" }, hidden ? el("button", { class: "btn quiet sm", title: `Expand ${hidden} lines above`, "aria-label": `Expand ${hidden} lines above`, onclick: () => toast("Context expansion reads from the repository") }, icon("expand")) : null),
      el("span", null, hunkCounts(h), h.fn ? el("span", { class: "fn" }, safe(h.fn)) : null));
  }
  function renderFiles() {
    const box = $("#files"); box.textContent = "";
    const note = $("#notice");
    if (!isModelled()) {
      note.hidden = false; note.textContent = "";
      note.append(icon("monitor"), "This prototype only has diff content for a1b2c3d–e4f5a6b.", el("span", { class: "spacer" }),
        el("button", { class: "btn sm", onclick: () => select(2, 5) }, "Back to a1b2c3d–e4f5a6b"));
      return;
    }
    note.hidden = true;
    D.files.forEach((f, idx) => {
      const st = fileStats(f), collapsed = S.collapsed.has(f.path), viewed = S.viewed.has(f.path);
      const own = ownComments().filter(c => c.file === f.path).length;
      const headerOthers = S.showOther ? S.comments.filter(c => c.view !== "range" && c.header && c.file === f.path) : [];
      const hasBidi = f.hunks.some(h => h.lines.some(l => INVIS.test(l)));
      const id = "file-" + f.path.replace(/[^\w]+/g, "-");
      const fileEl = el("section", { class: "file" + (collapsed ? " collapsed" : ""), id, "data-path": f.path, "data-od-id": id, "aria-label": f.path },
        el("div", { class: "fhead" },
          el("button", { class: "btn quiet icon sm chev", "aria-expanded": String(!collapsed), "aria-label": collapsed ? "Expand file" : "Collapse file", onclick: () => { collapsed ? S.collapsed.delete(f.path) : S.collapsed.add(f.path); renderAll(); } }, icon("chev-d")),
          el("span", { class: "status " + f.status, title: { A: "Added", M: "Modified", D: "Deleted" }[f.status], text: f.status }),
          pathEl(f.path),
          el("button", { class: "btn quiet icon sm copy", "aria-label": "Copy path", title: "Copy path", onclick: () => { navigator.clipboard && navigator.clipboard.writeText(f.path).catch(() => {}); toast("Copied " + f.path); } }, icon("copy")),
          el("span", { class: "counts" }, el("span", { class: "add-n", text: "+" + st.a }), el("span", { class: "del-n", text: MINUS + st.d })),
          hasBidi ? el("span", { class: "hidden-chip", title: "This file contains invisible bidi control characters" }, icon("warn"), "1 hidden character") : null,
          el("span", { class: "spacer" }),
          own ? el("span", { class: "fcom" }, ccount(own)) : null,
          el("label", { class: "viewed", title: "Mark as viewed (v)" },
            el("input", { type: "checkbox", checked: viewed, onchange: e => { if (e.target.checked) { S.viewed.add(f.path); S.collapsed.add(f.path); } else { S.viewed.delete(f.path); S.collapsed.delete(f.path); } renderAll(); } }), "Viewed")));
      if (headerOthers.length && !collapsed) {
        const open = S.openHeader.has(f.path);
        const list = el("div", { class: "fother-list", hidden: !open }, headerOthers.map(c => otherComment(c, true)));
        fileEl.append(el("div", { class: "fother", "data-od-id": "file-other-comments-" + idx },
          el("button", { class: "fother-toggle", "aria-expanded": String(open), onclick: () => { open ? S.openHeader.delete(f.path) : S.openHeader.add(f.path); renderAll(); } },
            el("span", { class: "chev" }, icon("chev")), icon("comment"),
            `${headerOthers.length} comment${headerOthers.length > 1 ? "s" : ""} on this file in other views`,
            el("span", { class: "reason", text: "· " + headerOthers.map(c => `${c.view}: line ${c.line}, ${c.reason}`).join("; ") })),
          list));
      }
      const body = el("div", { class: "fbody" });
      const hl = new Set(ownComments().filter(c => c.file === f.path).map(c => c.side + c.line));
      if (!collapsed) (S.layout === "split" ? renderSplit : renderUnified)(f, body, hl);
      fileEl.append(body);
      box.append(fileEl);
    });
  }

  /* ─── comment strip + active file ─── */
  const scroller = $("#diffscroll");
  function renderStrip() {
    const strip = $("#strip"); strip.textContent = "";
    const H = scroller.scrollHeight, h = strip.clientHeight;
    const vp = el("div", { class: "vp" }); strip.append(vp);
    const sTop = scroller.getBoundingClientRect().top;
    scroller.querySelectorAll(".comment, .ocomment, .fother").forEach(c => {
      if (c.closest(".fother-list")) return;
      const y = c.getBoundingClientRect().top - sTop + scroller.scrollTop;
      const other = !c.classList.contains("comment");
      const label = other ? "Comment from another view" : "Your comment";
      strip.append(el("button", { class: other ? "other" : "", style: `top:${Math.round((y / H) * h)}px`, title: label, "aria-label": label, onclick: () => { scroller.scrollTop = y - 80; } }));
    });
    updateViewport();
  }
  function updateViewport() {
    const vp = $("#strip .vp"); if (!vp) return;
    const H = scroller.scrollHeight, h = $("#strip").clientHeight;
    vp.style.top = (scroller.scrollTop / H) * h + "px"; vp.style.height = Math.max(12, (scroller.clientHeight / H) * h) + "px";
  }
  function trackActive() {
    const top = scroller.getBoundingClientRect().top + 56;
    let cur = null;
    scroller.querySelectorAll(".file").forEach(f => { if (f.getBoundingClientRect().top <= top) cur = f.dataset.path; });
    cur = cur || (D.files[0] && D.files[0].path);
    if (cur !== S.activeFile) {
      S.activeFile = cur;
      document.querySelectorAll(".trow[data-path]").forEach(r => r.classList.toggle("active", r.dataset.path === cur));
    }
  }
  scroller.addEventListener("scroll", () => { updateViewport(); trackActive(); }, { passive: true });
  window.addEventListener("resize", renderStrip);
  function scrollToFile(p) {
    const f = scroller.querySelector(`.file[data-path="${CSS.escape(p)}"]`); if (!f) return;
    scroller.scrollTop = f.offsetTop - 12;
  }
  function scrollToLine(p, n) {
    S.collapsed.delete(p); renderAll();
    const f = scroller.querySelector(`.file[data-path="${CSS.escape(p)}"]`);
    const r = f && f.querySelector(`[data-line="new${n}"]`);
    if (r) { scroller.scrollTop = r.offsetTop - 160; r.classList.add("hl"); }
  }

  /* ─── controls ─── */
  $("#layoutSeg").addEventListener("click", e => {
    const b = e.target.closest("button"); if (!b) return;
    S.layout = b.dataset.layout;
    $("#layoutSeg").querySelectorAll("button").forEach(x => x.setAttribute("aria-pressed", String(x === b)));
    renderAll();
  });
  $("#wsBtn").addEventListener("click", e => { S.hideWs = !S.hideWs; e.currentTarget.setAttribute("aria-pressed", String(S.hideWs)); renderAll(); });
  $("#otherBtn").addEventListener("click", e => { S.showOther = !S.showOther; e.currentTarget.setAttribute("aria-checked", String(S.showOther)); renderAll(); });
  $("#reviewBtn").addEventListener("click", () => toast("Review panel (Submit / Approve) opens here as a drawer"));

  // Theme: system → light → dark
  const THEMES = [null, "light", "dark"], TICON = { null: "monitor", light: "sun", dark: "moon" };
  S.theme = document.documentElement.dataset.theme || localStorage.getItem("llmvet-theme") || null;
  function applyTheme() {
    if (S.theme) document.documentElement.dataset.theme = S.theme; else delete document.documentElement.dataset.theme;
    const b = $("#themeBtn"), lbl = "Theme: " + (S.theme || "system");
    b.setAttribute("aria-label", lbl); b.title = lbl; b.textContent = ""; b.append(icon(TICON[S.theme], "i"));
  }
  $("#themeBtn").addEventListener("click", () => {
    S.theme = THEMES[(THEMES.indexOf(S.theme) + 1) % 3];
    if (!document.documentElement.hasAttribute("data-theme-locked")) localStorage.setItem("llmvet-theme", S.theme || "");
    applyTheme();
  });

  // Sidebar resize
  (function () {
    const r = $("#resizer"), ws = $("#workspace");
    const setW = w => ws.style.setProperty("--sidebar-w", Math.max(260, Math.min(480, w)) + "px");
    r.addEventListener("pointerdown", e => {
      r.setPointerCapture(e.pointerId); r.classList.add("dragging");
      const move = ev => setW(ev.clientX);
      const up = () => { r.classList.remove("dragging"); r.removeEventListener("pointermove", move); r.removeEventListener("pointerup", up); renderStrip(); };
      r.addEventListener("pointermove", move); r.addEventListener("pointerup", up);
    });
    r.addEventListener("keydown", e => {
      const w = $(".sidebar").getBoundingClientRect().width;
      if (e.key === "ArrowLeft") setW(w - 16); if (e.key === "ArrowRight") setW(w + 16);
    });
  })();

  // Keyboard shortcuts (never while typing)
  document.addEventListener("keydown", e => {
    if (e.target.closest("input, textarea") || e.metaKey || e.ctrlKey || e.altKey) return;
    const idx = D.files.findIndex(f => f.path === S.activeFile);
    if (e.key === "j" || e.key === "k") { const n = D.files[Math.max(0, Math.min(D.files.length - 1, idx + (e.key === "j" ? 1 : -1)))]; scrollToFile(n.path); }
    if (e.key === "v" && S.activeFile) { const p = S.activeFile; if (S.viewed.has(p)) { S.viewed.delete(p); S.collapsed.delete(p); } else { S.viewed.add(p); S.collapsed.add(p); } renderAll(); }
    if (e.key === "s") $(`#layoutSeg [data-layout="${S.layout === "split" ? "unified" : "split"}"]`).click();
    if (e.key === "Escape" && S.composer) { S.composer = null; renderAll(); }
  });

  /* ─── render ─── */
  function renderAll(resetScroll) {
    const y = scroller.scrollTop;
    renderStack(); renderViewbar(); renderCommitList(); renderFiles(); renderTree();
    $("#reviewCount").textContent = String(S.comments.length);
    scroller.scrollTop = resetScroll ? 0 : y;
    S.activeFile = null; trackActive(); renderStrip();
  }
  applyTheme(); renderWarnings(); renderAll();
  // Restore the reviewer's last position (UX §5.8): mid-way through callback.go,
  // with its header stuck and the comments around line 42 in view.
  (function restore() {
    const row = scroller.querySelector('#file-internal-auth-callback-go [data-line="new27"]');
    if (row) { scroller.scrollTop = row.offsetTop - 40 - 28; trackActive(); updateViewport(); }
  })();
})();
