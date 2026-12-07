/* D5: inline comment composer states, in context inside internal/auth/token.go
 * in the a1b2c3d–e4f5a6b view. Uses the same composer as the review screen. */
(function () {
  const { composerEl, el, icon } = window.LLMVET_REVIEW;
  const MINUS = "−";
  /* The excerpt is the real token.go diff around comment #5 (the 5-line block
   * in the range view), so its line numbers match every other screen. */
  const D = window.LLMVET_DATA;
  const C = D.comments.find(c => c.view === "range" && c.end > c.line);
  const tokenGo = D.files.find(f => f.path === C.file);
  const ROWS = [];
  for (const h of tokenGo.hunks) { let o = h.o, n = h.n; for (const l of h.lines) {
    const t = l[0] === "+" ? "add" : l[0] === "-" ? "del" : "ctx";
    ROWS.push([t, t !== "add" ? o : null, t !== "del" ? n : null, l.slice(1).replace(/[⟦⟧]/g, "")]);
    if (t !== "add") o++; if (t !== "del") n++; } }
  const from = ROWS.findIndex(r => r[2] === C.line - 3), to = ROWS.findIndex(r => r[2] === C.end + 2);
  const KW = new Set(["func", "if", "return", "nil", "var", "const", "type", "struct", "for", "range", "err"]);
  const TY = new Set(["error", "Token", "Time", "string", "int"]);
  function hl(text) { // small Go highlighter for the excerpt: comments, strings, keywords, calls, types
    const out = []; const re = /(\/\/.*$)|("(?:[^"\\]|\\.)*")|([A-Za-z_]\w*)|([^A-Za-z_"\/]+|\/)/g; let m;
    while ((m = re.exec(text))) {
      if (m[1]) out.push([m[1], "t-cmt"]); else if (m[2]) out.push([m[2], "t-str"]);
      else if (m[3]) out.push([m[3], KW.has(m[3]) && m[3] !== "err" ? "t-kw" : TY.has(m[3]) ? "t-ty" : text[re.lastIndex] === "(" ? "t-fn" : null]);
      else out.push([m[4], null]);
    }
    return out;
  }
  const LINES = ROWS.slice(from, to + 1).map(([t, o, n, x]) => [t, o, n, hl(x)]);
  const oc = LINES.filter(r => r[0] !== "add").length, nc = LINES.filter(r => r[0] !== "del").length;
  const HUNK = `@@ -${LINES.find(r => r[1] != null)[1]},${oc} +${LINES[0][2]},${nc} @@`;
  const RANGE_BODY = C.body, A = C.line, Z = C.end, ONE = C.line + 1;

  function savedComment(body, where, ago) {
    return el("div", { class: "comment", "data-od-id": "saved-comment" },
      el("div", { class: "chead" }, el("span", { class: "who", text: "You" }), el("span", { text: ago }), el("span", { class: "loc", text: where }),
        el("span", { class: "acts" }, el("button", { class: "btn quiet" }, icon("pencil"), "Edit"), el("button", { class: "btn quiet danger" }, icon("trash"), "Delete"))),
      el("div", { class: "cbody", text: body }));
  }

  /* cfg: { hover, band:[a,b], dragEnd, after: newLine, thread: () => Node } */
  function frame(cfg) {
    const body = el("div", { class: "fbody" });
    body.append(el("div", { class: "hunk" }, el("span", { class: "exp" }, el("button", { class: "btn quiet sm", "aria-label": "Expand lines above", title: "Expand lines above" }, icon("expand"))), el("span", null, HUNK, el("span", { class: "fn", text: "func validateToken(t *Token, now time.Time) error {" }))));
    for (const [t, o, n, toks] of LINES) {
      const inBand = cfg.band && n >= cfg.band[0] && n <= cfg.band[1];
      const row = el("div", { class: `ln ${t}` + (cfg.hover === n ? " is-hover" : "") + (inBand ? " selband" : "") },
        el("span", { class: "no" }, o ?? ""),
        el("span", { class: "no" }, n == null ? "" : String(n), el("button", { class: "addc" + (cfg.dragEnd === n ? " is-drag" : ""), tabindex: "-1", "aria-label": `Comment on new line ${n}` }, icon("plus"))),
        el("span", { class: "sg", "aria-hidden": "true", text: t === "add" ? "+" : t === "del" ? MINUS : " " }),
        el("span", { class: "code" }, t === "add" ? el("span", { class: "sr", text: "added: " }) : null, ...toks.map(([x, c]) => (c ? el("span", { class: c, text: x }) : document.createTextNode(x)))));
      body.append(row);
      if (cfg.after === n && cfg.thread) body.append(el("div", { class: "cthread side-new" }, cfg.thread()));
    }
    return el("div", { class: "file cs-file" },
      el("div", { class: "fhead" }, el("button", { class: "btn quiet icon sm chev", "aria-label": "Collapse file" }, icon("chev-d")),
        el("span", { class: "status M", title: "Modified", text: "M" }),
        el("span", { class: "path" }, el("span", { class: "dir", text: "internal/auth/" }), el("span", { class: "base", text: "token.go" })),
        el("span", { class: "counts" }, el("span", { class: "add-n", text: "+22" }), el("span", { class: "del-n", text: "−7" })),
        el("span", { class: "spacer" }), el("label", { class: "viewed" }, el("input", { type: "checkbox" }), "Viewed")),
      body);
  }

  const STATES = [
    { n: "1", t: "Hover", d: "Hovering a line shows the gutter + on the new-line number. Click it, press c, or drag down the gutter for a range.", cfg: { hover: ONE } },
    { n: "2", t: "New comment", d: "The composer opens under the line with the textarea focused. Save stays disabled while the text is empty.", cfg: { after: ONE, thread: () => composerEl({ focus: true }) } },
    { n: "3", t: "Editing", d: "Edit replaces the saved comment in place with the same composer, pre-filled. The gutter band shows the lines it covers.", cfg: { band: [A, Z], after: Z, thread: () => composerEl({ value: RANGE_BODY, edit: true, range: [A, Z], focus: false }) } },
    { n: "4a", t: "Multi-line: selecting", d: "Drag from + on the first line to the last, or Shift-click. The band runs continuously through both gutters; the composer opens under the last line.", cfg: { band: [A, Z], dragEnd: Z, after: Z, thread: () => composerEl({ value: RANGE_BODY, range: [A, Z], focus: false }) } },
    { n: "4b", t: "Multi-line: saved", d: "The saved comment names its range. The band stays only while the comment is hovered or selected.", cfg: { after: Z, thread: () => savedComment(RANGE_BODY, `lines ${A}–${Z}`, "just now") } },
    { n: "5", t: "Esc after typing", d: "Esc or Cancel with unsaved text asks inline. Keep editing has focus; Esc again returns to the text. An empty composer closes without asking.", cfg: { after: ONE, thread: () => composerEl({ value: "Should an empty refresh token be ErrNoToken or its own error?", confirm: true, focus: false }) } },
    { n: "6", t: "View changed", d: "The diff under the composer changed (new commit or edit). The text is kept and can be copied; Save is disabled until the view is reloaded.", cfg: { after: ONE, thread: () => composerEl({ value: "Should an empty refresh token be ErrNoToken or its own error?", stale: true, focus: false }) } },
  ];

  const grid = document.querySelector("[data-sheet]");
  for (const s of STATES) {
    grid.append(el("figure", { class: "state", "data-od-id": "composer-state-" + s.n },
      el("figcaption", null, el("span", { class: "chip", text: s.n }), el("b", { text: s.t }), el("span", { text: s.d })),
      frame(s.cfg)));
  }
})();
