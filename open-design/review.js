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
  const INVIS = /([\u0000-\u0008\u000B-\u001F\u007F\u200B-\u200F\u202A-\u202E\u2066-\u2069\uFEFF])/;
  const INVIS_NAME = { "0007": "BELL", "0008": "BACKSPACE", "001B": "ESCAPE", "007F": "DELETE", "200B": "ZERO WIDTH SPACE", "200C": "ZERO WIDTH NON-JOINER", "200D": "ZERO WIDTH JOINER", "200E": "LEFT-TO-RIGHT MARK", "200F": "RIGHT-TO-LEFT MARK", "202A": "LEFT-TO-RIGHT EMBEDDING", "202B": "RIGHT-TO-LEFT EMBEDDING", "202C": "POP DIRECTIONAL FORMATTING", "202D": "LEFT-TO-RIGHT OVERRIDE", "202E": "RIGHT-TO-LEFT OVERRIDE", "2066": "LEFT-TO-RIGHT ISOLATE", "2067": "RIGHT-TO-LEFT ISOLATE", "2068": "FIRST STRONG ISOLATE", "2069": "POP DIRECTIONAL ISOLATE", "FEFF": "ZERO WIDTH NO-BREAK SPACE" };
  /* Untrusted text → fragment; invisible/bidi controls become visible badges. */
  function safe(str) {
    const f = document.createDocumentFragment();
    for (const part of String(str).split(INVIS)) {
      if (!part) continue;
      if (INVIS.test(part) && part.length === 1) {
        const cp = part.codePointAt(0).toString(16).toUpperCase().padStart(4, "0");
        f.append(el("span", { class: "bidi", title: `U+${cp} ${INVIS_NAME[cp] || "CONTROL CHARACTER"} (invisible control character, shown for safety)`, text: "U+" + cp }));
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
  const PAGE = window.LLMVET_PAGE || {};
  /* State pages (UX §12, 9–10) adjust the sample data here, before anything renders. */
  if (PAGE.attention) {
    D.commits = D.commits.map(c => c.sha === "b2c3d4e" ? { ...c, subject: "fix\u001b[K\u0007" } : c);
    D.commitDetails.b2c3d4e = { full: "b2c3d4e7f6a5b4c3d2e1f0a9b8c7d6e5f4a3b2c1", subject: "fix\u001b[K\u0007",
      body: "Return 400 instead of 502 when the provider rejects the code.",
      author: "Claude <agent@sandbox.invalid>", authored: "Sun 6 Dec 2026, 09:58:12 +0000",
      committer: "Claude <agent@sandbox.invalid>", committed: "Sun 6 Dec 2026, 09:58:12 +0000",
      parent: "a1b2c3d", parentSubject: "Add OAuth callback handler", signature: { state: "none" } };
  }
  if (PAGE.emptyCommit) {
    D.commits = D.commits.concat({ sha: "0f1e2d3", subject: "Start oauth-refresh work", time: "4h", signed: "good", files: 0, add: 0, del: 0 });
    D.commitDetails["0f1e2d3"] = { full: "0f1e2d3c4b5a69788796a5b4c3d2e1f0a9b8c7d6", subject: "Start oauth-refresh work",
      body: "Empty commit created with --allow-empty to mark where the agent's work begins.",
      author: "Claude <agent@sandbox.invalid>", authored: "Sun 6 Dec 2026, 08:12:40 +0000",
      committer: "Claude <agent@sandbox.invalid>", committed: "Sun 6 Dec 2026, 08:12:40 +0000",
      parent: "9f8e7d6", parentSubject: "Merge pull request #212 from ops/ci-cache", signature: { state: "good", key: "agent-signing-key" } };
  }
  const stackRows = [
    { id: "unstaged", group: "unc", name: "Unstaged", add: 25, del: 1, files: 4 },
    { id: "staged", group: "unc", name: "Staged", add: 12, del: 2, files: 1 },
    ...D.commits.map(c => ({ ...c, id: c.sha, group: "com" })),
  ];
  const commitFiles = { e4f5a6b: ["refresh_test.go"], c3d4e5f: ["token.go", "errors.go"], b2c3d4e: ["callback.go"], a1b2c3d: ["callback.go", "routes.go", "go.mod", "go.sum"], "0f1e2d3": [] };
  const LAST = stackRows.length - 1;

  /* Views with modelled diff content. Where other views' comments land is
   * computed from the comments' anchors (UX §3.3), see placement() below. */
  const VIEWS = {
    range: { files: D.files },
    c3d4e5f: { files: D.VIEW_FILES.c3d4e5f },
    Uncommitted: { files: D.uncommitted },
  };
  if (PAGE.attention) VIEWS.b2c3d4e = { files: D.VIEW_FILES.b2c3d4e };
  if (PAGE.emptyCommit) VIEWS["0f1e2d3"] = { files: [] };
  const VIEW_LABEL = { range: "a1b2c3d–e4f5a6b", Unstaged: "Unstaged", Staged: "Staged", Uncommitted: "Uncommitted" };
  const VIEW_SEL = { range: [2, 5], Unstaged: [0, 0], Staged: [1, 1], Uncommitted: [0, 1] };
  stackRows.forEach((r, i) => { if (r.group === "com") VIEW_SEL[r.sha] = [i, i]; });
  const SEL_VIEW = Object.fromEntries(Object.entries(VIEW_SEL).map(([k, v]) => [v.join("-"), k]));
  const viewLabel = v => VIEW_LABEL[v] || v;

  const init = PAGE.sel || [2, 5];
  const S = {
    layout: PAGE.layout || "unified", hideWs: false, showOther: true, hideUntracked: false, detailsOpen: true,
    sel: { a: init[0], b: init[1] }, anchor: init[0], focus: init[0],
    viewed: new Set(["range:cmd/server/routes.go"]),
    collapsed: new Set(["range:cmd/server/routes.go"]),
    openOther: new Set(), openHeader: new Set(),
    composer: null, activeFile: null, theme: null,
    comments: D.comments.map(c => ({ ...c, code: c.code.slice() })),
  };
  const viewId = () => SEL_VIEW[`${S.sel.a}-${S.sel.b}`] || `r${S.sel.a}-${S.sel.b}`;
  const view = () => VIEWS[viewId()];
  const isModelled = () => !!view();
  const files = () => { const v = view(); return v ? v.files.filter(f => !(S.hideUntracked && f.untracked)) : []; };
  /* A comment is the view's own if it was written there; the Uncommitted view
   * owns the comments of both its layers. */
  const LAYERS = ["Unstaged", "Staged"];
  const isOwn = (c, v = viewId()) => c.view === v || (v === "Uncommitted" && LAYERS.includes(c.view));
  const ownComments = () => S.comments.filter(c => isOwn(c));
  const inlineOwn = () => ownComments().filter(c => !c.outdated);
  const vkey = p => viewId() + ":" + p;
  /* Where comment c shows in view v (UX §3.3), or null:
   * - outdated: at the file header, "outdated";
   * - own: inline at its own lines;
   * - its line exists in this view's diff: inline, collapsed, at that line;
   * - written in an uncommitted layer and shown in a commit view whose file differs: header, "line changed since". */
  function placement(c, v) {
    const V = VIEWS[v]; if (!V) return null;
    const f = V.files.find(f => f.path === c.file); if (!f) return null;
    if (c.outdated) return { mode: "header", reason: "outdated" };
    if (isOwn(c, v)) return { mode: "own" };
    const a = D.anchor(f, c);
    if (a) return { mode: "inline", side: c.side, line: a.end };
    if (LAYERS.includes(c.view) && !LAYERS.includes(v) && v !== "Uncommitted") return { mode: "header", reason: "line changed since" };
    return null;
  }
  /* Comments placed in the current view in a mode other than own-inline. */
  function placed(mode) {
    if (!view() || (!S.showOther && mode === "inline")) return [];
    return S.comments.map(c => ({ c, p: placement(c, viewId()) })).filter(x => x.p && x.p.mode === mode && (S.showOther || isOwn(x.c)))
      .map(({ c, p }) => ({ ...c, at: { side: p.side || c.side, line: p.line || c.end }, reason: p.reason }));
  }
  const countFor = id => S.comments.filter(c => c.view === id).length;

  /* ─── view naming ─── */
  function viewInfo() {
    const rows = stackRows.slice(S.sel.a, S.sel.b + 1);
    const g = rows[0].group;
    if (g === "unc") {
      if (rows.length === 2) return { name: "Uncommitted", mono: false, files: 5, add: 37, del: 3, desc: "Staged and unstaged changes, including 3 untracked files; commits not included" };
      const r = rows[0];
      return { name: r.name, mono: false, files: r.files, add: r.add, del: r.del, desc: r.id === "unstaged" ? "Unstaged changes, including 3 untracked files" : "Staged changes (HEAD → index)" };
    }
    const newest = rows[0], oldest = rows[rows.length - 1];
    const files = new Set(rows.flatMap(r => commitFiles[r.sha])).size;
    const add = rows.reduce((s, r) => s + r.add, 0), del = rows.reduce((s, r) => s + r.del, 0);
    if (rows.length === 1) {
      const below = stackRows[S.sel.a + 1];
      return { name: newest.sha, sub: newest.subject, mono: true, files, add, del, desc: `Commit ${newest.sha} against its parent ${below && below.group === "com" ? below.sha : "9f8e7d6"}` };
    }
    return { name: `${oldest.sha}–${newest.sha}`, sub: `(${rows.length} commits)`, mono: true, files, add, del, desc: `${rows.length} commits ${oldest.sha}–${newest.sha}; uncommitted changes not included` };
  }

  /* ─── header: warnings ─── */
  function renderWarnings() {
    const pop = $("#warnPop"); pop.textContent = "";
    const items = [
      ...(PAGE.attention ? [{ t: ".gitattributes changed in this range", d: ["Adds “internal/auth/*_test.go -diff”, which makes git hide those diffs. llmvet shows them anyway."], go: () => toast(".gitattributes is in a1b2c3d") }] : []),
      { t: "New dependency", d: ["golang.org/x/oauth2 v0.24.0 added in go.mod; go.sum changed"], go: () => scrollToFile("go.mod") },
      { t: "Hidden character in a test", d: ["‮ (right-to-left override) in internal/auth/refresh_test.go:73"], go: () => scrollToLine("internal/auth/refresh_test.go", 73) },
      { t: "Unsigned commit", d: ["b2c3d4e “fix” has no signature"], go: () => select(4, 4) },
    ];
    $("#warnBtn").childNodes[1].textContent = `${items.length} need attention`;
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
    const sel = !PAGE.gone && i >= S.sel.a && i <= S.sel.b;
    if (PAGE.gone && r.sha === "e4f5a6b") r = { ...r, sha: "7d8e9f0", isNew: true };
    const cls = ["srow", r.group === "unc" ? "layer" : "commit", i === 0 && "first", sel && "sel", sel && i === S.sel.a && "sel-first", sel && i === S.sel.b && "sel-last"].filter(Boolean).join(" ");
    const row = el("div", { class: cls, role: "option", id: "row-" + r.id, "aria-selected": String(sel), tabindex: i === S.focus ? "0" : "-1", "data-od-id": "stack-row-" + r.id,
      onclick: e => clickRow(i, e.shiftKey) },
      el("span", { class: "rail" }, el("i")));
    if (r.group === "unc") {
      row.append(el("span", { class: "name", text: r.name }),
        el("span", { class: "stats" }, el("span", { class: "add-n", text: "+" + r.add }), el("span", { class: "del-n", text: MINUS + r.del })),
        ccount(countFor(r.name)));
    } else {
      row.title = r.subject;
      if (r.isNew) row.classList.add("is-new");
      row.append(el("span", { class: "sha", text: r.sha }), el("span", { class: "subj" }, r.isNew ? el("span", { class: "newtag", text: "new" }) : null, safe(r.subject)), el("span", { class: "time", text: r.time }), sigIcon(r), ccount(countFor(r.sha)));
    }
    return row;
  }
  function renderStack() {
    const st = $("#stack"); st.textContent = "";
    const multi = S.sel.b > S.sel.a && !PAGE.gone;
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
    const vc = multi ? ownComments().length : 0;
    st.append(...build(0, 1),
      el("div", { class: "marker", "data-od-id": "head-marker" }, el("span", { class: "rail" }), el("span", { class: "tag", text: "HEAD" }), el("hr"),
        vc ? el("span", { class: "vtag", title: `${vc} comments in the selected view` }, icon("comment"), `${vc} in view`) : el("span")),
      ...build(2, LAST),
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
    const nav = $("#commitNav"), single = S.sel.a === S.sel.b && stackRows[S.sel.a].group === "com";
    nav.hidden = !single; $("#commitNavSep").hidden = !single; nav.textContent = "";
    if (single) nav.append(
      el("button", { "aria-label": "Newer commit (K)", title: "Newer commit  K", disabled: S.sel.a <= 2, onclick: () => stepCommit(-1) }, icon("chev-u"), el("span", { class: "lbl", text: "Newer" }), el("span", { class: "kbd", text: "K" })),
      el("button", { "aria-label": "Older commit (J)", title: "Older commit  J", disabled: S.sel.a >= LAST, onclick: () => stepCommit(1) }, icon("chev-d"), el("span", { class: "lbl", text: "Older" }), el("span", { class: "kbd", text: "J" })));
  }
  function stepCommit(d) {
    if (S.sel.a !== S.sel.b || stackRows[S.sel.a].group !== "com") return;
    const n = S.sel.a + d; if (n >= 2 && n <= LAST) select(n, n);
  }

  /* ─── commits in view ─── */
  function renderCommitList() {
    const box = $("#clist"); box.textContent = "";
    const rows = stackRows.slice(S.sel.a, S.sel.b + 1);
    if (unavailable() === "error" || unavailable() === "offline") return;
    if (rows.length === 1 && D.commitDetails[rows[0].sha]) { box.append(commitDetails(rows[0], D.commitDetails[rows[0].sha])); return; }
    if (rows.length < 2 || rows[0].group !== "com") return;
    const wrap = el("div", { class: "clist", "data-od-id": "commits-in-view" },
      el("div", { class: "clist-head" }, el("span", { class: "label", text: "Commits in this view" }), el("span", { class: "mono muted", text: String(rows.length) }), el("span", { class: "hint", text: "Select one to narrow the view" })));
    rows.forEach((r, k) => wrap.append(el("button", { class: "crow", "data-od-id": "commit-row-" + r.sha, onclick: () => select(S.sel.a + k, S.sel.a + k), title: r.subject },
      el("span", { class: "sha", text: r.sha }), el("span", { class: "subj" }, safe(r.subject)),
      el("span", { class: "author", title: "Claimed author (from commit metadata, not verified)" }, safe("Claude <agent@sandbox.invalid>")),
      el("span", { class: "st" }, el("span", { class: "add-n", text: "+" + r.add }), " ", el("span", { class: "del-n", text: MINUS + r.del })),
      r.signed === "good" ? el("span", { class: "sigtag" }, icon("sig"), "Signed") : el("span", { class: "sigtag none" }, icon("nosig"), "Unsigned"),
      el("span", { class: "cc" }, ccount(countFor(r.sha))),
      el("span", { class: "t", text: r.time + " ago" }))));
    box.append(wrap);
  }

  function commitDetails(r, d) {
    const open = S.detailsOpen;
    const sig = d.signature.state === "good"
      ? el("span", { class: "sigtag" }, icon("sig"), "Good signature")
      : el("span", { class: "sigtag none" }, icon("nosig"), "Unsigned");
    const head = el("button", { class: "cd-head", "aria-expanded": String(open), onclick: () => { S.detailsOpen = !S.detailsOpen; renderAll(); } },
      el("span", { class: "chev" }, icon("chev")),
      el("span", { class: "label", text: "Commit" }),
      el("span", { class: "mono cd-sha", text: r.sha }),
      open ? null : el("span", { class: "cd-subj" }, safe(d.subject)),
      el("span", { class: "spacer" }),
      open ? null : el("span", { class: "cd-who" }, safe(d.author.replace(/\s*<.*$/, "")), " · ", r.time + " ago"),
      sig);
    const wrap = el("section", { class: "cdetail" + (open ? " open" : ""), "data-od-id": "commit-details", "aria-label": "Commit details" }, head);
    if (!open) return wrap;
    const copy = el("button", { class: "btn quiet icon sm", "aria-label": "Copy full SHA", title: "Copy full SHA", onclick: () => { navigator.clipboard && navigator.clipboard.writeText(d.full).catch(() => {}); toast("Copied " + d.full); } }, icon("copy"));
    const parentRow = stackRows.findIndex(x => x.sha === d.parent);
    const dd = (k, ...v) => [el("dt", { text: k }), el("dd", null, ...v)];
    wrap.append(el("div", { class: "cd-body" },
      el("div", { class: "cd-msg" }, el("div", { class: "cd-title" }, safe(d.subject)), el("div", { class: "cd-text" }, safe(d.body))),
      el("dl", { class: "cd-meta" },
        ...dd("Commit", el("span", { class: "mono cd-full" }, d.full), copy),
        ...dd("Parent", el("button", { class: "linkish", onclick: () => select(parentRow, parentRow), title: "Go to " + d.parent }, el("span", { class: "mono", text: d.parent }), el("span", { class: "muted" }, safe(d.parentSubject)))),
        ...dd("Author", el("span", { class: "cd-claim" }, safe(d.author), el("span", { class: "claim", title: "From commit metadata; not verified", text: "claimed" })), el("span", { class: "cd-date", text: d.authored })),
        ...dd("Committer", el("span", { class: "cd-claim" }, safe(d.committer), el("span", { class: "claim", title: "From commit metadata; not verified", text: "claimed" })), el("span", { class: "cd-date", text: d.committed })),
        ...dd("Signature", d.signature.state === "good" ? [el("span", { class: "sigtag" }, icon("sig"), "Good signature"), el("span", { class: "cd-date" }, "signed by ", el("span", { class: "mono", text: d.signature.key }))] : el("span", { class: "sigtag none" }, icon("nosig"), "Unsigned")))));
    return wrap;
  }

  /* ─── file tree ─── */
  const STATUS = { A: "Added", M: "Modified", D: "Deleted", L: "Symlink", B: "Binary" };
  function statusEl(f) {
    const t = STATUS[f.status] + (f.untracked ? ", untracked" : "");
    if (f.status === "L") return el("span", { class: "status L", title: t, "aria-label": t }, icon("link"));
    if (f.status === "B") return el("span", { class: "status B", title: t, "aria-label": t }, icon("binary"));
    return el("span", { class: "status " + f.status, title: t, "aria-label": t, text: f.status });
  }
  function countsEl(f, st) {
    if (f.kind === "binary") return el("span", { class: "size", text: f.size });
    if (f.kind === "symlink") return el("span");
    return el("span", { class: "counts" }, el("span", { class: "add-n", text: "+" + st.a }), el("span", { class: "del-n", text: MINUS + st.d }));
  }
  function fileStats(f) { let a = 0, d = 0; f.hunks.forEach(h => h.lines.forEach(l => { if (l[0] === "+") a++; else if (l[0] === "-") d++; })); return { a, d }; }
  function renderTree() {
    const t = $("#tree"); t.textContent = "";
    const q = $("#filterInput").value.trim().toLowerCase();
    if (!isModelled()) { t.append(el("div", { class: "muted", style: "padding:8px 12px;font-size:var(--text-xs)", text: "Files for this view aren't modelled in the prototype." })); renderProgress(); return; }
    if (unavailable()) { t.append(el("div", { class: "tmsg", text: TREE_MSG[unavailable()] })); renderProgress(); return; }
    let lastDir = null;
    for (const f of files()) {
      if (q && !f.path.toLowerCase().includes(q)) continue;
      const i = f.path.lastIndexOf("/"), dir = i >= 0 ? f.path.slice(0, i) : "";
      if (dir && dir !== lastDir) t.append(el("div", { class: "trow dir", role: "treeitem", "aria-expanded": "true" }, icon("chev-d"), el("span", { class: "fname" }, safe(dir + "/"))));
      lastDir = dir;
      const st = fileStats(f), own = ownComments().filter(c => c.file === f.path).length;
      const other = placed("inline").concat(placed("header")).filter(c => c.file === f.path && !isOwn(c)).length;
      const viewed = S.viewed.has(vkey(f.path));
      const hidden = f.hunks.some(h => h.lines.some(l => INVIS.test(l)));
      t.append(el("button", { class: "trow" + (viewed ? " viewed" : "") + (S.activeFile === f.path ? " active" : ""), role: "treeitem", style: dir ? "padding-left:18px" : null, "data-path": f.path, "data-od-id": "tree-" + f.path.replace(/[^\w]+/g, "-"), onclick: () => scrollToFile(f.path), title: f.path },
        viewed ? el("span", { class: "vcheck", title: "Viewed", "aria-label": "Viewed" }, icon("check")) : el("span"),
        statusEl(f),
        el("span", { class: "fname" }, safe(f.path.slice(i + 1))),
        el("span", { class: "meta" }, hidden ? el("span", { class: "twarn", title: "Contains a hidden control character", "aria-label": "Contains a hidden control character" }, icon("warn")) : null, f.untracked ? el("span", { class: "chip ui untracked", title: "Untracked file", text: "untracked" }) : null, own ? ccount(own) : null, other ? el("span", { class: "other", title: `${other} in other views`, text: `+${other}` }) : null),
        el("span", { class: "meta" }, countsEl(f, st))));
    }
    renderProgress();
  }
  function renderProgress() {
    const p = $("#progress"); p.textContent = "";
    if (!isModelled()) return;
    const fs = files(), n = fs.filter(f => S.viewed.has(vkey(f.path))).length, tot = fs.length;
    if (!tot || unavailable()) return;
    p.append(el("span", { class: "bar", role: "progressbar", "aria-valuemin": "0", "aria-valuemax": String(tot), "aria-valuenow": String(n), "aria-label": "Files viewed" }, el("b", { style: `width:${(n / tot) * 100}%` })), `${n}/${tot} viewed`);
  }
  $("#filterInput").addEventListener("input", renderTree);
  $("#untrackedChk").addEventListener("change", e => { S.hideUntracked = e.target.checked; renderAll(); });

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
    const own = inlineOwn().filter(c => c.file === file && c.side === side && c.end === line);
    const others = placed("inline").filter(c => c.file === file && c.at.side === side && c.at.line === line);
    const comp = S.composer && S.composer.file === file && S.composer.side === side && S.composer.line === line && !S.composer.editId;
    if (!own.length && !others.length && !comp) return null;
    const th = el("div", { class: "cthread side-" + side });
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
  const lineLabel = c => (c.side === "old" ? "old " : "") + (c.end > c.line ? `lines ${c.line}–${c.end}` : `line ${c.line}`);
  function ownComment(c) {
    return el("div", { class: "comment", id: "cm-" + c.id, "data-cid": c.id, "data-od-id": "comment-" + c.id },
      el("div", { class: "chead" }, el("span", { class: "who", text: "You" }), el("span", { text: c.age === "now" ? "just now" : c.age + " ago" }), el("span", { class: "loc", text: lineLabel(c) }),
        el("span", { class: "acts" },
          el("button", { class: "btn quiet", onclick: () => openComposer({ file: c.file, side: c.side, line: c.line, editId: c.id }) }, icon("pencil"), "Edit"),
          el("button", { class: "btn quiet danger", onclick: () => { S.comments = S.comments.filter(x => x.id !== c.id); renderAll(); toast("Comment deleted"); } }, icon("trash"), "Delete"))),
      el("div", { class: "cbody" }, bodyFrag(c.body)));
  }
  function otherComment(c, forceOpen) {
    const open = forceOpen || S.openOther.has(c.id);
    const vs = VIEW_SEL[c.view];
    const isSha = /^[0-9a-f]{7}$/.test(c.view) || c.view === "range";
    const box = el("div", { class: "ocomment" + (open ? " open" : ""), id: "cm-" + c.id, "data-cid": c.id, "data-od-id": "other-comment-" + c.id },
      el("div", { class: "orow" },
        el("button", { class: "otog", "aria-expanded": String(open), onclick: () => { S.openOther.has(c.id) ? S.openOther.delete(c.id) : S.openOther.add(c.id); renderAll(); } },
          el("span", { class: "chev" }, icon("chev")),
          el("span", { class: isSha ? "chip" : "chip ui", title: "Written in view " + viewLabel(c.view), text: viewLabel(c.view) }),
          el("span", { class: "who", text: "You · " + c.age + " ago" }),
          el("span", { class: "preview" }, bodyFrag(c.body))),
        el("button", { class: "goto", onclick: () => { select(vs[0], vs[1]); toast(`Switched to ${viewLabel(c.view)}`); } }, "Go to view", icon("arrow"))),
      el("div", { class: "obody" }, bodyFrag(c.body),
        el("span", { class: "ometa" }, `Written on ${c.file.split("/").pop()}:${c.end > c.line ? c.line + "–" + c.end : c.line} in ${viewLabel(c.view)}` + (c.reason ? ` · ${c.reason}` : c.at && c.at.line !== c.line ? ` · translated to line ${c.at.line}` : " · placed here by line translation") + ". Edit it in its own view.")));
    return box;
  }
  function newComment(at, body) {
    const f = files().find(f => f.path === at.file);
    let row = null;
    for (const h of f.hunks) for (const r of prepLines(h)) if ((at.side === "old" ? r.o : r.n) === at.line && r.t !== (at.side === "old" ? "add" : "del")) row = row || r;
    const view = viewId() === "Uncommitted" ? (f.layer === "staged" ? "Staged" : "Unstaged") : viewId();
    return { id: "n" + Date.now(), view, file: at.file, side: at.side, line: at.line, end: at.line, body, age: "now",
      code: [plain(row.text).trim()], kind: row.t === "del" ? "removed line" : row.t === "add" ? "added line" : "unchanged line" };
  }
  function composer(edit) {
    return window.LLMVET_REVIEW.composerEl({
      value: edit ? edit.body : "", edit: !!edit, where: edit ? (edit.side === "old" ? "old line " : "line ") + edit.line : null,
      onSave: v => {
        if (edit) edit.body = v;
        else S.comments.push(newComment(S.composer, v));
        S.composer = null; renderAll();
      },
      onCancel: () => { S.composer = null; renderAll(); },
    });
  }
  function openComposer(c) { S.composer = c; renderAll(); }

  function renderUnified(f, body, hl) {
    for (const h of f.hunks) {
      body.append(hunkRow(h));
      for (const r of prepLines(h)) {
        const side = r.t === "del" ? "old" : "new", line = r.t === "del" ? r.o : r.n;
        const hid = INVIS.test(r.text);
        const row = el("div", { class: `ln ${r.t}` + (hl.has(side + line) ? " hl" : "") + (hid ? " warnline" : ""), "data-line": side + line },
          el("span", { class: "no" }, hid ? el("span", { class: "gwarn", title: "This line contains a hidden control character", "aria-label": "Hidden control character on this line" }, icon("warn")) : null, r.o ?? ""),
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
      const h = hl.has(side + line) && !(k === "L" && r.t === "ctx") ? " hlc" : "";
      return [el("span", { class: `no ${kind} ${k === "L" ? "left" : ""}` }, line ?? "", addBtn(f.path, side, line)),
        el("span", { class: `sg ${kind}${h}`, "aria-hidden": "true", text: r.t === "add" ? "+" : r.t === "del" ? MINUS : " " }),
        el("span", { class: `code ${kind}${h}` }, r.t === "add" ? el("span", { class: "sr", text: "added: " }) : r.t === "del" ? el("span", { class: "sr", text: "removed: " }) : null, code(r.text, r.t, f.path.endsWith(".go")))];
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
          body.append(el("div", { class: "ln", "data-line": r ? "new" + r.n : "old" + l.o, "data-old": l ? "old" + l.o : null }, ...cell(l, "L"), ...cell(r, "R")));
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
    const why = unavailable();
    if (why) { note.hidden = true; box.append(panelFor(why)); return; }
    if (!isModelled()) {
      note.hidden = false; note.textContent = "";
      note.append(icon("monitor"), "This prototype only has diff content for a1b2c3d–e4f5a6b.", el("span", { class: "spacer" }),
        el("button", { class: "btn sm", onclick: () => select(2, 5) }, "Back to a1b2c3d–e4f5a6b"));
      return;
    }
    note.hidden = true;
    files().forEach((f, idx) => {
      const st = fileStats(f), collapsed = S.collapsed.has(vkey(f.path)), viewed = S.viewed.has(vkey(f.path));
      const own = ownComments().filter(c => c.file === f.path).length;
      const headerOthers = placed("header").filter(c => c.file === f.path);
      const hasBidi = f.hunks.some(h => h.lines.some(l => INVIS.test(l)));
      const id = "file-" + f.path.replace(/[^\w]+/g, "-");
      const fileEl = el("section", { class: "file" + (collapsed ? " collapsed" : ""), id, "data-path": f.path, "data-od-id": id, "aria-label": f.path },
        el("div", { class: "fhead" },
          el("button", { class: "btn quiet icon sm chev", "aria-expanded": String(!collapsed), "aria-label": collapsed ? "Expand file" : "Collapse file", onclick: () => { collapsed ? S.collapsed.delete(vkey(f.path)) : S.collapsed.add(vkey(f.path)); renderAll(); } }, icon("chev-d")),
          statusEl(f),
          pathEl(f.path),
          el("button", { class: "btn quiet icon sm copy", "aria-label": "Copy path", title: "Copy path", onclick: () => { navigator.clipboard && navigator.clipboard.writeText(f.path).catch(() => {}); toast("Copied " + f.path); } }, icon("copy")),
          countsEl(f, st),
          f.layer && viewId() === "Uncommitted" ? el("span", { class: "chip ui", title: `From the ${f.layer} layer`, text: f.layer }) : null,
          f.untracked ? el("span", { class: "chip ui untracked", title: "Untracked file", text: "untracked" }) : null,
          hasBidi ? el("span", { class: "hidden-chip", title: "This file contains invisible bidi control characters" }, icon("warn"), "1 hidden character") : null,
          el("span", { class: "spacer" }),
          own ? el("span", { class: "fcom" }, ccount(own)) : null,
          el("label", { class: "viewed", title: "Mark as viewed (v)" },
            el("input", { type: "checkbox", checked: viewed, onchange: e => { const k = vkey(f.path); if (e.target.checked) { S.viewed.add(k); S.collapsed.add(k); } else { S.viewed.delete(k); S.collapsed.delete(k); } renderAll(); } }), "Viewed")));
      if (headerOthers.length && !collapsed) {
        const open = S.openHeader.has(f.path);
        const list = el("div", { class: "fother-list", hidden: !open }, headerOthers.map(c => otherComment(c, true)));
        fileEl.append(el("div", { class: "fother", "data-od-id": "file-other-comments-" + idx },
          el("button", { class: "fother-toggle", "aria-expanded": String(open), onclick: () => { open ? S.openHeader.delete(f.path) : S.openHeader.add(f.path); renderAll(); } },
            el("span", { class: "chev" }, icon("chev")), icon("comment"),
            headerOthers.every(c => isOwn(c)) ? `${headerOthers.length} outdated comment${headerOthers.length > 1 ? "s" : ""} on this file` : `${headerOthers.length} comment${headerOthers.length > 1 ? "s" : ""} on this file in other views`,
            el("span", { class: "reason", text: "· " + headerReason(headerOthers) })),
          list));
      }
      const body = el("div", { class: "fbody" });
      const hl = new Set(inlineOwn().filter(c => c.file === f.path).flatMap(c => Array.from({ length: c.end - c.line + 1 }, (_, k) => c.side + (c.line + k))));
      if (!collapsed && f.kind) body.append(fileCard(f));
      else if (!collapsed) (S.layout === "split" ? renderSplit : renderUnified)(f, body, hl);
      fileEl.append(body);
      box.append(fileEl);
    });
  }

  function headerReason(list) {
    if (list.length === 1) { const c = list[0]; return `${viewLabel(c.view)}: ${lineLabel(c)}, ${c.reason}`; }
    const by = {}; list.forEach(c => { by[c.reason] = (by[c.reason] || 0) + 1; });
    return Object.entries(by).map(([r, n]) => `${n} ${r}`).join(", ");
  }
  function fileCard(f) {
    if (f.kind === "symlink") return el("div", { class: "fcard", "data-od-id": "symlink-card" }, icon("link", "i"),
      el("span", null, "symlink ", el("span", { class: "arrow", text: "→" }), " ", el("span", { class: "mono target" }, safe(f.target))),
      el("span", { class: "fcard-note", text: f.untracked ? "new link, no diff body" : "link target changed" }));
    return el("div", { class: "fcard", "data-od-id": "binary-card" }, icon("binary", "i"),
      el("span", null, `binary file, ${f.size}, not shown`),
      el("span", { class: "fcard-note", text: f.untracked ? "untracked" : "" }));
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
    cur = cur || (files()[0] && files()[0].path);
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
  function scrollToLine(p, n, side = "new") {
    S.collapsed.delete(vkey(p)); renderAll();
    const f = scroller.querySelector(`.file[data-path="${CSS.escape(p)}"]`);
    const r = f && (f.querySelector(`[data-line="${side}${n}"]`) || f.querySelector(`[data-old="${side}${n}"]`));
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
  /* Review drawer (UX §6): overlays the diff from the right; R toggles, Esc closes. */
  const RV = window.LLMVET_REVIEW;
  let drawer = null;
  function openDrawer(extra = {}) {
    closeDrawer(true);
    drawer = RV.renderDrawer({
      framing: "changes", ...extra,
      onClose: () => closeDrawer(),
      onNavigate: c => {
        closeDrawer();
        const target = LAYERS.includes(c.view) ? "Uncommitted" : c.view, vs = VIEW_SEL[target];
        if (vs && viewId() !== target) select(vs[0], vs[1]);
        const f = VIEWS[target] && files().find(f => f.path === c.path);
        if (f) scrollToLine(c.path, c.start, c.side); else toast(`${c.path}:${c.line} in ${viewLabel(c.view)}`);
      },
      onFinish: kind => { location.href = { changes: "review-done-changes.html", notes: "review-done-notes.html", approved: "review-done-approved.html", discarded: "index.html" }[kind]; },
      comments: S.comments,
      onChange: (ch, it) => { if (ch.type === "delete") S.comments = S.comments.filter(c => c.id !== ch.id); else { const c = S.comments.find(c => c.id === ch.id); if (c && it) c.body = it.body; } renderAll(); },
    });
    document.body.append(drawer);
    $("#reviewBtn").setAttribute("aria-expanded", "true");
    if (!extra.focusApprove) setTimeout(() => drawer && drawer.querySelector(".dr-overall").focus({ preventScroll: true }), 0);
  }
  function closeDrawer(silent) {
    if (!drawer) return; drawer.remove(); drawer = null;
    $("#reviewBtn").setAttribute("aria-expanded", "false"); if (!silent) $("#reviewBtn").focus();
  }
  $("#reviewBtn").addEventListener("click", () => (drawer ? closeDrawer() : openDrawer()));
  document.addEventListener("keydown", e => {
    if (e.key === "Escape" && drawer && !S.composer && !e.target.closest(".composer, .dr-editwrap")) {
      const pop = drawer.querySelector(".dr-pop:not([hidden])");
      if (pop) { pop.hidden = true; drawer.querySelector('[data-od-id="discard-review"]').focus(); } else closeDrawer();
    }
  });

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
    const fs = files(), idx = fs.findIndex(f => f.path === S.activeFile);
    if ((e.key === "j" || e.key === "k") && fs.length) { const n = fs[Math.max(0, Math.min(fs.length - 1, idx + (e.key === "j" ? 1 : -1)))]; scrollToFile(n.path); }
    if (e.key === "J") stepCommit(1);
    if (e.key === "K") stepCommit(-1);
    if (e.key === "v" && S.activeFile) { const k = vkey(S.activeFile); if (S.viewed.has(k)) { S.viewed.delete(k); S.collapsed.delete(k); } else { S.viewed.add(k); S.collapsed.add(k); } renderAll(); }
    if (e.key === "r") $("#reviewBtn").click();
    if (e.key === "s") $(`#layoutSeg [data-layout="${S.layout === "split" ? "unified" : "split"}"]`).click();
  });

  /* ─── states: banners, connection, empty / error panels, loading (UX §5.8, §12 9–10) ─── */
  const ORDER_B = ["service", "client", "gone", "changed"];
  S.banners = new Set(PAGE.banners || []);
  function banner(kind) {
    const B = {
      service: { cls: "warn", role: "alert", ic: "cloud-off", body: [el("b", { text: "Can't reach the llmvet service." }), " Retrying… Your comments are saved by the service."],
        acts: [el("button", { class: "btn sm", onclick: () => toast("Retrying now") }, "Retry now")] },
      client: { cls: "neutral", role: "status", ic: "unplug", body: [el("b", { text: "The agent's llmvet (sandboxes · sandbox-oauth-1) disconnected." }), " Views you've loaded and your comments stay available, and you can still finish the review."], acts: [] },
      gone: { cls: "warn", role: "status", ic: "warn", body: [el("b", { text: "This selection no longer exists:" }), " ", el("span", { class: "mono" }, "e4f5a6b"), " is no longer in the branch. Showing the last loaded diff."],
        acts: [el("button", { class: "btn sm", onclick: () => $("#stack").focus() }, "Select a view"), el("button", { class: "btn quiet sm", onclick: () => { S.banners.delete("gone"); renderBanners(); } }, "Keep reading")] },
      changed: { cls: "neutral", role: "status", ic: "reload", body: [el("b", { text: "This view changed" }), el("span", { class: "muted", text: " · the agent edited internal/auth/token.go" })],
        acts: [el("button", { class: "btn sm", onclick: () => { S.banners.delete("changed"); renderAll(); toast("Reloaded a1b2c3d–e4f5a6b"); } }, icon("reload"), "Reload")] },
    }[kind];
    return el("div", { class: "banner " + B.cls, role: B.role, "data-od-id": "banner-" + kind }, icon(B.ic, "i lead"), el("span", { class: "btext" }, ...B.body), el("span", { class: "spacer" }), ...B.acts);
  }
  function renderBanners() {
    const b = $("#banners"); b.textContent = "";
    ORDER_B.filter(k => S.banners.has(k)).forEach(k => b.append(banner(k)));
  }
  function setConn() {
    const c = document.querySelector(".source .conn"); if (!c) return;
    if (PAGE.disconnected) { c.textContent = ""; c.classList.add("off"); c.append(el("span", { class: "dot off", "aria-hidden": "true" }), "disconnected 3 min ago"); }
    if (PAGE.service) { c.textContent = ""; c.classList.add("off"); c.append(el("span", { class: "dot off", "aria-hidden": "true" }), "status unknown"); }
  }
  /* Why the current view has no diff to show, if it doesn't. */
  function unavailable() {
    if (PAGE.gitError && viewId() === "c3d4e5f") return "error";
    if (PAGE.disconnected && isModelled() && viewId() !== "range") return "offline";
    if (isModelled() && !view().files.length) return "empty";
    return null;
  }
  function statePanel(ic, title, text, extra, acts) {
    return el("section", { class: "state-panel", "data-od-id": "state-panel" }, el("span", { class: "ic", "aria-hidden": "true" }, icon(ic, "i")),
      el("h2", null, ...[].concat(title)), text ? el("p", null, ...[].concat(text)) : null, extra || null, acts && acts.length ? el("div", { class: "acts" }, ...acts) : null);
  }
  function panelFor(why) {
    const back = el("button", { class: "btn" + (why === "error" ? " quiet" : ""), onclick: () => select(2, 5) }, "Back to a1b2c3d–e4f5a6b");
    if (why === "error") return statePanel("git", "Couldn't load this view: git diff failed",
      "The agent's llmvet ran git and it exited with an error. The review and your comments are unaffected.",
      el("pre", { class: "errcmd", "aria-label": "Failing command" }, el("span", { class: "muted", text: "$ " }), "git diff --no-color c3d4e5f^ c3d4e5f\n", safe("fatal: bad object c3d4e5f"), el("span", { class: "muted", text: "\nexit status 128" })),
      [el("button", { class: "btn", onclick: () => toast("Retrying git diff") }, icon("reload"), "Retry"), back]);
    if (why === "offline") return statePanel("unplug", "Not available while the agent's llmvet is disconnected",
      ["This view was never loaded, so there's no copy of its diff. It loads when the agent reconnects. Views you've loaded: ", el("span", { class: "mono" }, "a1b2c3d–e4f5a6b"), "."], null, [back]);
    return statePanel("empty", "This commit changes no files.", ["It may be a marker created with ", el("span", { class: "mono" }, "git commit --allow-empty"), "; there is nothing to comment on here."], null,
      [el("button", { class: "btn", onclick: () => stepCommit(-1) }, icon("chev-u"), "Newer commit")]);
  }
  const TREE_MSG = { error: "Files didn't load.", offline: "Not loaded before the agent disconnected.", empty: "No files in this commit." };

  /* Nothing to review: only HEAD and base, both uncommitted layers empty. */
  function renderNothing() {
    document.querySelector(".warnings").hidden = true;
    const st = $("#stack"); st.textContent = "";
    const layer = (name, first) => el("div", { class: "srow layer disabled" + (first ? " first" : ""), role: "option", "aria-selected": "false", "aria-disabled": "true", title: name + ": no changes" },
      el("span", { class: "rail" }, el("i")), el("span", { class: "name", text: name }), el("span", { class: "empty", text: "no changes" }), el("span"));
    st.append(layer("Unstaged", true), layer("Staged"),
      el("div", { class: "marker", "data-od-id": "head-marker" }, el("span", { class: "rail" }), el("span", { class: "tag", text: "HEAD" }), el("hr"), el("span", { class: "mono", text: "9f8e7d6" })),
      el("div", { class: "marker base", "data-od-id": "base-marker" }, el("span", { class: "rail" }, el("i")), el("span", { class: "tag", text: "base 9f8e7d6" }), el("hr"), el("span", { text: "= HEAD" })));
    document.querySelectorAll("[data-group]").forEach(b => (b.disabled = true));
    const vn = $("#vname"); vn.textContent = ""; vn.append(el("span", { class: "range", text: "main.." }), el("span", { class: "dotsep", text: "·" }), el("span", { text: "0 files" }));
    $("#vdesc").textContent = "No commits after 9f8e7d6 and no uncommitted changes";
    document.querySelector(".vtools").hidden = true;
    $("#tree").textContent = ""; $("#tree").append(el("div", { class: "tmsg", text: "No files to review." }));
    $("#filesCount").textContent = "0"; $("#progress").textContent = ""; $("#reviewCount").textContent = "0";
    $("#clist").textContent = ""; $("#notice").hidden = true;
    const box = $("#files"); box.textContent = "";
    box.append(statePanel("empty", ["Nothing to review in ", el("span", { class: "mono" }, "main.."), ": no commits after ", el("span", { class: "mono" }, "9f8e7d6"), " and no uncommitted changes."],
      "This page updates by itself when the agent commits or edits a file. You can still approve or discard the review."));
    $("#strip").textContent = "";
    document.title = "main.. · payments-api · llmvet";
  }

  /* Loading: skeletons in the places content will appear. */
  function renderLoading() {
    document.querySelector(".warnings").hidden = true;
    const sk = (w, cls = "") => el("span", { class: "sk " + cls, style: `width:${w}` });
    const st = $("#stack"); st.textContent = ""; st.setAttribute("aria-busy", "true");
    const row = (w1, w2) => el("div", { class: "srow skrow", "aria-hidden": "true" }, el("span", { class: "rail" }, el("i")), sk(w1), sk(w2), el("span"));
    st.append(row("64px", "40px"), row("52px", "40px"),
      el("div", { class: "marker" }, el("span", { class: "rail" }), el("span", { class: "tag", text: "HEAD" }), el("hr"), el("span")),
      row("56px", "150px"), row("56px", "120px"), row("56px", "40px"), row("56px", "140px"));
    const t = $("#tree"); t.textContent = ""; t.setAttribute("aria-busy", "true");
    [["40%", 0], ["55%", 1], ["48%", 1], ["60%", 1], ["44%", 1], ["30%", 0], ["34%", 0]].forEach(([w, ind]) =>
      t.append(el("div", { class: "trow skrow", "aria-hidden": "true", style: ind ? "padding-left:18px" : null }, el("span"), sk("12px"), sk(w), el("span"), sk("36px"))));
    const vn = $("#vname"); vn.textContent = ""; vn.append(sk("220px", "lg"));
    $("#vdesc").textContent = ""; $("#vdesc").append(sk("340px"));
    $("#filesCount").textContent = ""; $("#progress").textContent = ""; $("#reviewCount").textContent = "0";
    $("#clist").textContent = ""; $("#notice").hidden = true; $("#strip").textContent = "";
    const box = $("#files"); box.textContent = ""; box.setAttribute("aria-busy", "true");
    box.append(el("span", { class: "sr", role: "status", text: "Loading the review" }));
    const W = ["62%", "48%", "20%", "8%", "", "56%", "70%", "40%", "24%", "8%", "", "66%", "52%", "30%", "10%", "58%", "44%", "18%"];
    for (const n of [18, 9]) {
      const body = el("div", { class: "fbody skbody" });
      W.slice(0, n).forEach((w, k) => body.append(el("div", { class: "ln skline", "aria-hidden": "true" }, el("span", { class: "no" }), el("span", { class: "no" }, sk("18px")), el("span", { class: "sg" }), el("span", { class: "code" }, w ? sk(w, "code") : null))));
      box.append(el("section", { class: "file skfile", "aria-hidden": "true" }, el("div", { class: "fhead" }, sk("16px"), sk("16px"), sk("240px"), el("span", { class: "spacer" }), sk("64px")), body));
    }
    document.title = "Loading · payments-api · llmvet";
  }

  /* Keyboard shortcuts overlay (?) */
  const K = (...alts) => alts.map(a => a.split("+"));
  const KEYS = [
    ["Navigation", [[K("j", "k"), "Next / previous file"], [K("n", "p"), "Next / previous hunk"], [K("J", "K"), "Next / previous commit"], [K("[", "]"), "Previous / next comment, across all views"]]],
    ["Stack", [[K("↑", "↓"), "Move"], [[["Shift", "↑"], ["↓"]], "Extend the selection"], [K("Enter"), "Apply"]]],
    ["Review", [[K("c"), "Comment on the focused line"], [K("v"), "Toggle Viewed"], [K("r"), "Open the review panel"], [K("Ctrl/⌘+Enter"), "Save a comment, or submit in the review panel"]]],
    ["Layout", [[K("s"), "Unified / split"], [K("f"), "Focus mode: hides the side column and the drawer"], [K("?"), "This overlay"], [K("Esc"), "Close / cancel"]]],
  ];
  let keysEl = null;
  function openKeys() {
    if (keysEl) return closeKeys();
    const combo = c => el("span", { class: "combo" }, ...c.flatMap((k, i) => [i ? el("span", { class: "plus", "aria-hidden": "true", text: "+" }) : null, el("kbd", { class: "kc", text: k })]));
    const keys = alts => el("span", { class: "keys" }, ...alts.flatMap((c, i) => [i ? el("span", { class: "or", text: "/" }) : null, combo(c)]));
    const grid = el("div", { class: "kgrid" });
    for (const [g, rows] of KEYS) grid.append(el("section", { class: "kgroup", "data-od-id": "shortcuts-" + g.toLowerCase() }, el("h3", { class: "label", text: g }),
      el("dl", null, ...rows.flatMap(([k, d]) => [el("dt", null, keys(k)), el("dd", { text: d })]))));
    const close = el("button", { class: "btn quiet icon sm", "aria-label": "Close (Esc)", title: "Close  Esc", onclick: closeKeys }, icon("x"));
    keysEl = el("div", { class: "kb-scrim", onclick: e => { if (e.target === keysEl) closeKeys(); } },
      el("div", { class: "kb-dialog", role: "dialog", "aria-modal": "true", "aria-labelledby": "kbTitle", "data-od-id": "shortcut-overlay" },
        el("header", null, el("h2", { id: "kbTitle", text: "Keyboard shortcuts" }), el("span", { class: "spacer" }), close),
        grid,
        el("footer", null, icon("info"), "Shortcuts never fire while you're typing in a text field. Press ", el("kbd", { class: "kc", text: "Esc" }), " to leave the field first.")));
    document.body.append(keysEl); $("#keysBtn").setAttribute("aria-expanded", "true"); close.focus();
  }
  function closeKeys() { if (!keysEl) return; keysEl.remove(); keysEl = null; $("#keysBtn").setAttribute("aria-expanded", "false"); $("#keysBtn").focus(); }
  $("#keysBtn").addEventListener("click", openKeys);
  document.addEventListener("keydown", e => {
    if (e.target.closest("input, textarea") || e.metaKey || e.ctrlKey || e.altKey) return;
    if (e.key === "?") { e.preventDefault(); openKeys(); }
    else if (e.key === "Escape" && keysEl) { e.stopImmediatePropagation(); closeKeys(); }
    else if (e.key === "f" && !keysEl) document.querySelector(".app").classList.toggle("focus-mode");
  }, true);

  /* ─── render ─── */
  function renderAll(resetScroll) {
    renderBanners();
    if (PAGE.nothing) return renderNothing();
    if (PAGE.loading) return renderLoading();
    const y = scroller.scrollTop;
    renderStack(); renderViewbar(); renderCommitList(); renderFiles(); renderTree();
    $("#untrackedBtn").hidden = S.sel.a !== 0;
    $("#untrackedN").textContent = String((view() ? view().files : []).filter(f => f.untracked).length);
    $("#filesCount").textContent = isModelled() && !["error", "offline"].includes(unavailable()) ? String(files().length) : "";
    $("#reviewCount").textContent = String(S.comments.length);
    scroller.scrollTop = resetScroll ? 0 : y;
    S.activeFile = null; trackActive(); renderStrip();
  }
  $("#layoutSeg").querySelectorAll("button").forEach(x => x.setAttribute("aria-pressed", String(x.dataset.layout === S.layout)));
  applyTheme(); renderWarnings(); setConn(); renderAll();
  if (PAGE.warnOpen) { $("#warnPop").hidden = false; $("#warnBtn").setAttribute("aria-expanded", "true"); }
  const hashFile = decodeURIComponent((location.hash.match(/file=([^&]+)/) || [])[1] || "");
  if (hashFile) { scrollToFile(hashFile); trackActive(); updateViewport(); }
  // Restore the reviewer's last position (UX §5.8): mid-way through callback.go,
  // with its header stuck and the comments around line 42 in view.
  if (!hashFile && viewId() === "range") (function restore() {
    const row = scroller.querySelector('#file-internal-auth-callback-go [data-line="new27"]');
    if (row) { scroller.scrollTop = row.offsetTop - 40 - 28; trackActive(); updateViewport(); }
  })();
  if (PAGE.drawer) {
    openDrawer(PAGE.drawer);
    if (PAGE.drawer.focusApprove) {
      const ap = drawer.querySelector('[data-od-id="approve-review"]');
      const body = drawer.querySelector(".dr-body"), pv = drawer.querySelector('[data-od-id="prompt-preview"]');
      body.scrollTop = pv.offsetTop - body.offsetTop - 12;
      ap.focus({ preventScroll: true });
    }
  }
  if (PAGE.scrollTo) {
    const r = scroller.querySelector(`.file[data-path="${PAGE.scrollTo[0]}"] [data-line="new${PAGE.scrollTo[1]}"]`);
    if (r) { scroller.scrollTop = r.offsetTop - 300; trackActive(); updateViewport(); }
  }
  if (PAGE.shortcuts) openKeys();
})();
