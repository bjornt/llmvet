/* D5: inline comment composer states, in context inside internal/auth/token.go
 * in the a1b2c3d–e4f5a6b view. Uses the same composer as the review screen. */
(function () {
  const { composerEl, el, icon } = window.LLMVET_REVIEW;
  const MINUS = "−";
  // Pre-tokenized lines: [kind, old, new, [[text, cls], …]]
  const T = (t, c) => [t, c];
  const LINES = [
    ["ctx", 6, 6, [T(")")]],
    ["ctx", 7, 7, []],
    ["add", null, 8, [T("// refresh renews tok in place. It returns errNilToken", "t-cmt")]],
    ["add", null, 9, [T("// when there is no token to refresh.", "t-cmt")]],
    ["add", null, 10, [T("func", "t-kw"), T(" "), T("refresh", "t-fn"), T("(tok *"), T("Token", "t-ty"), T(") "), T("error", "t-ty"), T(" {")]],
    ["add", null, 11, [T("\tif", "t-kw"), T(" tok == "), T("nil", "t-kw"), T(" {")]],
    ["add", null, 12, [T("\t\treturn", "t-kw"), T(" errNilToken")]],
    ["add", null, 13, [T("\t}")]],
    ["add", null, 14, [T("\treturn", "t-kw"), T(" provider."), T("Refresh", "t-fn"), T("(tok)")]],
    ["add", null, 15, [T("}")]],
    ["ctx", 8, 16, []],
    ["ctx", 9, 17, [T("// maxRefreshAge bounds how long a refresh token is trusted.", "t-cmt")]],
  ];
  const RANGE_BODY = "This block duplicates the helper in util.go.";

  function savedComment(body, where, ago) {
    return el("div", { class: "comment", "data-od-id": "saved-comment" },
      el("div", { class: "chead" }, el("span", { class: "who", text: "You" }), el("span", { text: ago }), el("span", { class: "loc", text: where }),
        el("span", { class: "acts" }, el("button", { class: "btn quiet" }, icon("pencil"), "Edit"), el("button", { class: "btn quiet danger" }, icon("trash"), "Delete"))),
      el("div", { class: "cbody", text: body }));
  }

  /* cfg: { hover, band:[a,b], dragEnd, after: newLine, thread: () => Node } */
  function frame(cfg) {
    const body = el("div", { class: "fbody" });
    body.append(el("div", { class: "hunk" }, el("span", { class: "exp" }, el("button", { class: "btn quiet sm", "aria-label": "Expand 5 lines above", title: "Expand 5 lines above" }, icon("expand"))), el("span", null, "@@ -6,4 +6,12 @@", el("span", { class: "fn", text: "import (" }))));
    for (const [t, o, n, toks] of LINES) {
      const inBand = cfg.band && n >= cfg.band[0] && n <= cfg.band[1];
      const row = el("div", { class: `ln ${t}` + (cfg.hover === n ? " is-hover" : "") + (inBand ? " selband" : "") },
        el("span", { class: "no" }, o ?? ""),
        el("span", { class: "no" }, String(n), el("button", { class: "addc" + (cfg.dragEnd === n ? " is-drag" : ""), tabindex: "-1", "aria-label": `Comment on new line ${n}` }, icon("plus"))),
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
    { n: "1", t: "Hover", d: "Hovering a line shows the gutter + on the new-line number. Click it, press c, or drag down the gutter for a range.", cfg: { hover: 11 } },
    { n: "2", t: "New comment", d: "The composer opens under the line with the textarea focused. Save stays disabled while the text is empty.", cfg: { after: 11, thread: () => composerEl({ focus: true }) } },
    { n: "3", t: "Editing", d: "Edit replaces the saved comment in place with the same composer, pre-filled. The gutter band shows the lines it covers.", cfg: { band: [10, 14], after: 14, thread: () => composerEl({ value: RANGE_BODY, edit: true, range: [10, 14], focus: false }) } },
    { n: "4a", t: "Multi-line: selecting", d: "Drag from + on line 10 to line 14, or Shift-click. The band runs continuously through both gutters; the composer opens under the last line.", cfg: { band: [10, 14], dragEnd: 14, after: 14, thread: () => composerEl({ value: RANGE_BODY, range: [10, 14], focus: false }) } },
    { n: "4b", t: "Multi-line: saved", d: "The saved comment names its range. The band stays only while the comment is hovered or selected.", cfg: { after: 14, thread: () => savedComment(RANGE_BODY, "lines 10–14", "just now") } },
    { n: "5", t: "Esc after typing", d: "Esc or Cancel with unsaved text asks inline. Keep editing has focus; Esc again returns to the text. An empty composer closes without asking.", cfg: { after: 11, thread: () => composerEl({ value: "Is errNilToken exported anywhere else?", confirm: true, focus: false }) } },
    { n: "6", t: "View changed", d: "The diff under the composer changed (new commit or edit). The text is kept and can be copied; Save is disabled until the view is reloaded.", cfg: { after: 11, thread: () => composerEl({ value: "Is errNilToken exported anywhere else?", stale: true, focus: false }) } },
  ];

  const grid = document.querySelector("[data-sheet]");
  for (const s of STATES) {
    grid.append(el("figure", { class: "state", "data-od-id": "composer-state-" + s.n },
      el("figcaption", null, el("span", { class: "chip", text: s.n }), el("b", { text: s.t }), el("span", { text: s.d })),
      frame(s.cfg)));
  }
})();
