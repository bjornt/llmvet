/* Stack component sheet: static renders of the live stack's row classes. */
(function () {
  const MINUS = "−";
  function el(tag, attrs, ...kids) {
    const n = document.createElement(tag);
    if (attrs) for (const [k, v] of Object.entries(attrs)) {
      if (v == null || v === false) continue;
      if (k === "class") n.className = v; else if (k === "text") n.textContent = v; else n.setAttribute(k, v === true ? "" : v);
    }
    for (const k of kids.flat()) if (k != null && k !== false) n.append(k instanceof Node ? k : document.createTextNode(String(k)));
    return n;
  }
  function icon(name) {
    const s = document.createElementNS("http://www.w3.org/2000/svg", "svg");
    s.setAttribute("class", "i sm"); s.setAttribute("aria-hidden", "true");
    const u = document.createElementNS("http://www.w3.org/2000/svg", "use"); u.setAttribute("href", "#i-" + name); s.append(u); return s;
  }
  const SIG = {
    good: ["sig good", "sig", "Good signature"], bad: ["sig bad", "sig-bad", "Bad signature"],
    unknown: ["sig unknown", "sig-unknown", "Signed with an unknown key"], none: ["sig", "nosig", "Unsigned"],
  };
  const sig = s => el("span", { class: SIG[s][0], title: SIG[s][2], "aria-label": SIG[s][2] }, icon(SIG[s][1]));
  const cnt = v => window.LLMVET_DATA.comments.filter(c => c.view === v).length;
  const cc = n => n ? el("span", { class: "ccount", title: `${n} comment${n > 1 ? "s" : ""}` }, icon("comment"), String(n)) : el("span");
  const szb = (a, d) => { const t = Math.min(28, Math.round(Math.log2(a + d + 1) * 4)); return el("span", { class: "szb", title: `+${a} ${MINUS}${d}` }, el("b", { style: `width:${Math.round(t * a / (a + d || 1))}px` }), el("b", { style: `width:${Math.round(t * d / (a + d || 1))}px` })); };

  const UNC = [
    { id: "unstaged", name: "Unstaged", add: 25, del: 1, c: cnt("Unstaged") },
    { id: "staged", name: "Staged", add: 12, del: 2, c: cnt("Staged") },
  ];
  const COMMITS = [
    { sha: "e4f5a6b", subject: "Add token refresh tests", time: "2h", sig: "good", add: 120, del: 0, c: cnt("e4f5a6b") },
    { sha: "c3d4e5f", subject: "Validate token expiry before refresh", time: "2h", sig: "good", add: 34, del: 9, c: cnt("c3d4e5f") },
    { sha: "b2c3d4e", subject: "fix", time: "3h", sig: "none", add: 3, del: 3, c: cnt("b2c3d4e") },
    { sha: "a1b2c3d", subject: "Add OAuth callback handler", time: "3h", sig: "good", add: 88, del: 4, c: cnt("a1b2c3d") },
  ];

  /* opts: sel [from,to] by id, hover id, focus id, disabled ids, out (bool), extra rows, details (bool) */
  function layerRow(r, o, first) {
    const dis = (o.disabled || []).includes(r.id);
    const row = el("div", { class: ["srow layer", first && "first", dis && "disabled", o.hover === r.id && "is-hover", o.focus === r.id && "kfocus"].filter(Boolean).join(" "), role: "option", "aria-selected": "false", "aria-disabled": dis ? "true" : null },
      el("span", { class: "rail" }, el("i")), el("span", { class: "name", text: r.name }));
    if (dis) row.append(el("span", { class: "empty", text: "no changes" }), el("span"));
    else row.append(el("span", { class: "stats" }, el("span", { class: "add-n", text: "+" + r.add }), el("span", { class: "del-n", text: MINUS + r.del })), cc(r.c));
    return row;
  }
  function commitRow(r, o) {
    const cls = ["srow commit", o.details && "detail", o.out && "out", r.isNew && "is-new", r.merge && "two", o.hover === r.sha && "is-hover", o.focus === r.sha && "kfocus"].filter(Boolean).join(" ");
    const subj = el("span", { class: "subj" }, r.isNew ? el("span", { class: "newtag", text: "new" }) : null, r.merge ? el("span", { class: "mergetag", text: "merge" }) : null, r.subject);
    const row = el("div", { class: cls, role: "option", "aria-selected": "false", title: r.subject },
      el("span", { class: "rail" }, el("i")), el("span", { class: "sha", text: r.sha }), subj,
      o.details ? szb(r.add, r.del) : null, el("span", { class: "time", text: r.time }), sig(r.sig), cc(r.c));
    if (r.merge) row.append(el("span", { class: "subline" }, r.author ? el("span", { class: "authb", title: "Author differs from the other commits (claimed)", text: r.author }) : null, " merge, compared with first parent"));
    if (o.hover === r.sha && o.tip) row.append(el("div", { class: "stip", role: "tooltip" }, el("span", { class: "mono", text: r.sha + " · " + r.time + " ago" }), el("b", { text: r.subject }), el("span", { text: "Claude <agent@sandbox.invalid> · +" + r.add + " " + MINUS + r.del })));
    return row;
  }
  function group(rows, ids, o, make) {
    const out = []; let band = null;
    const [a, b] = o.sel || [];
    const ia = ids.indexOf(a), ib = ids.indexOf(b);
    rows.forEach((r, i) => {
      const row = make(r, i);
      const inSel = ia >= 0 && ib >= 0 && i >= ia && i <= ib;
      if (inSel) {
        row.classList.add("sel"); row.setAttribute("aria-selected", "true");
        if (i === ia) row.classList.add("sel-first"); if (i === ib) row.classList.add("sel-last");
        if (ia !== ib) { if (!band) { band = el("div", { class: "band" }); out.push(band); } band.append(row); return; }
      }
      out.push(row);
    });
    return out;
  }
  function stack(o) {
    const commits = (o.extra || []).concat(o.commits || COMMITS);
    const st = el("div", { class: "stack", role: "listbox", "aria-multiselectable": "true", "aria-label": "Stack" });
    st.append(...group(UNC, UNC.map(r => r.id), o, (r, i) => layerRow(r, o, i === 0)));
    st.append(el("div", { class: "marker" }, el("span", { class: "rail" }), el("span", { class: "tag", text: "HEAD" }), el("hr"), o.inView ? el("span", { class: "vtag" }, icon("comment"), o.inView) : el("span")));
    if (o.out) st.append(el("div", { class: "scope-row" }, el("span", { class: "rail" }), el("span", { text: "outside the requested scope" }), el("hr")));
    st.append(...group(commits, commits.map(r => r.sha), o, r => commitRow(r, o)));
    if (!o.out) st.append(el("div", { class: "marker base" }, el("span", { class: "rail" }, el("i")), el("span", { class: "tag", text: "base 9f8e7d6" }), el("hr"), el("span", { text: "not reviewed" })));
    st.append(el("button", { class: "earlier", type: "button" }, icon("chev-d"), "Show earlier commits"));
    if (o.hint) st.append(el("div", { class: "stack-hint", role: "status" }, icon("info"), el("span", { text: o.hint })));
    return st;
  }
  function frame(o) {
    const f = el("div", { class: "sframe" + (o.wide ? " wide" : "") },
      el("div", { class: "section-head" }, el("span", { class: "label", text: "Stack" }), el("span", { class: "spacer" }),
        el("button", { class: "btn quiet", type: "button", title: "Select all uncommitted layers" }, "Uncommitted"),
        el("button", { class: "btn quiet", type: "button", title: "Select all commits" }, "All commits")),
      stack(o));
    if (o.legend) f.append(o.legend());
    return f;
  }
  function sigLegend() {
    return el("div", { class: "legend" },
      el("div", { class: "legend-title", text: "Signature badges: shape and label, never colour alone" }),
      ...["good", "bad", "unknown", "none"].map(s => el("div", { class: "legend-item" }, sig(s), el("span", { text: { good: "Good signature", bad: "Bad signature", unknown: "Unknown key", none: "Unsigned (b2c3d4e)" }[s] }))),
      el("div", { class: "legend-title", text: "Change size: log scale, added | removed" }),
      el("div", { class: "legend-item" }, szb(3, 3), el("span", { text: "+3 −3" })),
      el("div", { class: "legend-item" }, szb(120, 0), el("span", { text: "+120 −0" })));
  }

  const STATES = [
    { n: 1, t: "Default, row hovered", d: "Hover lightens the row; after a short delay a tooltip shows the full subject, author and size. The default view on open is all commits in the range.", o: { sel: ["e4f5a6b", "a1b2c3d"], hover: "c3d4e5f", tip: true, inView: `${cnt("range")} in view` } },
    { n: 2, t: "One commit selected", d: "Click selects a single layer. A single row gets the fill and left bar but no band.", o: { sel: ["c3d4e5f", "c3d4e5f"] } },
    { n: 3, t: "Range a1b2c3d–e4f5a6b", d: "One continuous band from the first row to the last. The 2px left bar marks the selection without relying on the fill colour.", o: { sel: ["e4f5a6b", "a1b2c3d"], inView: `${cnt("range")} in view` } },
    { n: 4, t: "Keyboard focus, not selected", d: "A neutral ring on b2c3d4e; c3d4e5f stays selected. ↑/↓ move focus, Shift+↑/↓ extend, Enter applies.", o: { sel: ["c3d4e5f", "c3d4e5f"], focus: "b2c3d4e" } },
    { n: 5, t: "Shift-click across HEAD", d: "From the range in state 3, Shift-click on Staged starts a new selection instead of extending across HEAD.", o: { sel: ["staged", "staged"], hint: "New selection at Staged. A view can't span commits and uncommitted changes." } },
    { n: 6, t: "Empty layer", d: "Staged has no changes: dashed dot, “no changes”, aria-disabled, skipped by click and arrow keys.", o: { sel: ["e4f5a6b", "a1b2c3d"], disabled: ["staged"], inView: `${cnt("range")} in view` } },
    { n: 7, t: "No range given", d: "llmvet without arguments: recent history is greyed out below HEAD but can still be selected and viewed.", o: { out: true, sel: ["b2c3d4e", "b2c3d4e"] } },
    { n: 8, t: "New commit arrives", d: "f6a7b8c lands on top with a “new” marker and HEAD moves above it. The selection keeps its meaning; it doesn't grow.", o: { sel: ["e4f5a6b", "a1b2c3d"], inView: `${cnt("range")} in view`, extra: [{ sha: "f6a7b8c", subject: "Handle refresh errors", time: "2m", sig: "good", add: 18, del: 4, c: 0, isNew: true }] } },
    { n: 9, t: "Row details", d: "Signature badges, a merge commit (compared with first parent), an author badge where the author differs, change-size bars, comment counts, and the Uncommitted / All commits group controls. Sidebar widened to 440px.", wide: true,
      o: { details: true, sel: ["c3d4e5f", "c3d4e5f"], legend: sigLegend, commits: [
        COMMITS[0], COMMITS[1],
        { sha: "7d8e9f0", subject: "Merge branch 'main' into agent/oauth-refresh", time: "3h", sig: "unknown", add: 41, del: 12, c: 0, merge: true, author: "Jamie Doe" },
        COMMITS[2], COMMITS[3]] } },
  ];

  document.querySelectorAll("[data-sheet]").forEach(host => {
    STATES.forEach(s => {
      host.append(el("figure", { class: "state" + (s.wide ? " wide" : ""), "data-od-id": `stack-state-${s.n}-${host.dataset.sheet}` },
        frame({ ...s.o, wide: s.wide }),
        el("figcaption", null, el("b", null, el("span", { class: "num", text: String(s.n) }), s.t), el("span", { text: s.d }))));
    });
  });
})();
