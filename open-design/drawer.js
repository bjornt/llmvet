/* llmvet review drawer, prompt preview and read-only comment summary.
 * Shared by the review screens, the drawer variants sheet and the end states.
 * Everything from the repository (paths, code) is inserted as text. */
(function () {
  /* ─── The review. Comments come from the one list in review-data.js
   * (window.LLMVET_DATA.comments); nothing here is hard-coded per comment. ─── */
  const D = window.LLMVET_DATA || { comments: [], commits: [], overall: "" };
  const REVIEW = { scope: "main..", branch: "agent/oauth-refresh", head: D.commits[0] ? D.commits[0].sha : "", base: "9f8e7d6", overall: D.overall };
  /* Drawer/prompt shape of a data comment. */
  const toItem = c => ({ id: c.id, view: c.view, path: c.file, side: c.side, start: c.line, line: c.end > c.line ? `${c.line}-${c.end}` : String(c.line),
    kind: c.kind, outdated: !!c.outdated, code: c.code || [], body: c.body });
  Object.defineProperty(REVIEW, "comments", { enumerable: true, get: () => D.comments.map(toItem) });

  /* View names. Commit views are a single SHA or "range" (the selected run). */
  const RANGE = (() => { const cs = D.commits; if (!cs.length) return null; const nw = cs[0].sha, old = cs[cs.length - 1].sha;
    return { name: `${old}–${nw}`, sub: `${cs.length} commits`, prompt: `Commits ${old}^..${nw} (${cs.length} commits)` }; })();
  function viewMeta(v) {
    if (v === "Unstaged" || v === "Staged") return { name: v, ui: true, prompt: v };
    if (v === "range" && RANGE) return RANGE;
    const cm = D.commits.find(x => x.sha === v);
    return { name: v, sub: cm ? cm.subject : "", prompt: `Commit ${v}${cm ? ` (${cm.subject})` : ""}` };
  }
  const VIEWS = new Proxy({}, { get: (_, v) => viewMeta(String(v)) });
  /* Unstaged, Staged, then commit views newest first (a view sorts by its newest commit). */
  function viewRank(v) {
    if (v === "Unstaged") return 0; if (v === "Staged") return 1;
    const i = v === "range" ? 0 : D.commits.findIndex(x => x.sha === v);
    return 2 + (i < 0 ? 99 : i) + (v === "range" ? 0 : 0.5);
  }
  const viewsOf = comments => [...new Set(comments.map(c => c.view))].sort((a, b) => viewRank(a) - viewRank(b));
  const ordered = comments => comments.slice().sort((a, b) => viewRank(a.view) - viewRank(b.view) || (a.path < b.path ? -1 : a.path > b.path ? 1 : 0) || a.start - b.start);
  const ORDER = { get list() { return viewsOf(REVIEW.comments); } };
  const FIRST = {
    changes: "The reviewer left the following comments on your changes. Address each one, then re-run the review.",
    approve: "The reviewer approved your changes and left the following notes. No changes are required.",
  };

  /* The exact text the agent receives (UX §6). Empty when there is nothing to say. */
  function promptText(framing, comments, overall) {
    if (!comments.length && !overall.trim()) return "";
    const out = [FIRST[framing], "", `Review of ${REVIEW.scope} on branch ${REVIEW.branch} (HEAD ${REVIEW.head}, base ${REVIEW.base}).`, ""];
    if (overall.trim()) { out.push("Overall:", ...overall.trim().split("\n").map(l => "> " + l), ""); }
    for (const c of ordered(comments)) {
      out.push(`${viewMeta(c.view).prompt}: ${c.path}:${c.line} (${c.kind}${c.outdated ? ", outdated: these lines changed since the comment" : ""})`);
      const code = c.code.length > 5 ? [...c.code.slice(0, 4), `… (${c.code.length - 4} more lines)`] : c.code;
      code.forEach(l => out.push("    " + l));
      c.body.split("\n").forEach(l => out.push("> " + l));
      out.push("");
    }
    while (out[out.length - 1] === "") out.pop();
    return out.join("\n");
  }

  /* ─── helpers ─── */
  function el(tag, attrs, ...kids) {
    const n = document.createElement(tag);
    if (attrs) for (const [k, v] of Object.entries(attrs)) {
      if (v == null || v === false) continue;
      if (k === "class") n.className = v; else if (k === "text") n.textContent = v;
      else if (k.startsWith("on")) n.addEventListener(k.slice(2), v); else n.setAttribute(k, v === true ? "" : v);
    }
    for (const k of kids.flat()) if (k != null && k !== false) n.append(k instanceof Node ? k : document.createTextNode(String(k)));
    return n;
  }
  function icon(name, cls = "i sm") {
    const s = document.createElementNS("http://www.w3.org/2000/svg", "svg");
    s.setAttribute("class", cls); s.setAttribute("aria-hidden", "true");
    const u = document.createElementNS("http://www.w3.org/2000/svg", "use"); u.setAttribute("href", "#i-" + name); s.append(u); return s;
  }
  function pathEl(p, line) {
    const i = p.lastIndexOf("/");
    return el("span", { class: "path dr-path", title: `${p}:${line}` },
      i >= 0 ? el("span", { class: "dir", text: p.slice(0, i + 1) }) : null,
      el("span", { class: "base", text: p.slice(i + 1) }), el("span", { class: "ln-no", text: ":" + line.replace("-", "–") }));
  }
  function viewHead(v, n) {
    const m = VIEWS[v];
    return el("div", { class: "dr-ghead" },
      el("span", { class: m.ui ? "chip ui" : "chip", text: m.name }),
      m.sub ? el("span", { class: "dr-gsub", text: m.sub }) : null,
      el("span", { class: "spacer" }),
      el("span", { class: "dr-gcount", title: `${n} comment${n > 1 ? "s" : ""}`, text: String(n) }));
  }

  /* Comments grouped by view. opts: { comments, readOnly, onNavigate, onChange } */
  function renderGroups(opts) {
    const box = el("div", { class: "dr-groups" });
    const comments = opts.comments;
    if (!comments.length) {
      box.append(el("div", { class: "dr-empty" }, icon("comment", "i"), el("div", null,
        el("b", { text: "No comments yet" }), el("span", { text: "Hover a line in the diff and click + to comment. You can still approve without comments." }))));
      return box;
    }
    for (const v of viewsOf(comments)) {
      const list = ordered(comments.filter(c => c.view === v));
      const g = el("section", { class: "dr-group", "data-od-id": "review-group-" + v.toLowerCase(), "aria-label": VIEWS[v].name }, viewHead(v, list.length));
      for (const c of list) g.append(item(c, opts));
      box.append(g);
    }
    return box;
  }
  function item(c, opts) {
    const multi = c.code.length > 1;
    const codeEl = el("div", { class: "dr-code", title: c.code.join("\n") }, el("span", { class: "sg" + (c.kind.startsWith("removed") ? " del" : " add"), "aria-hidden": "true", text: c.kind.startsWith("removed") ? "−" : "+" }),
      el("span", { class: "txt", text: c.code[0].trim() }), multi ? el("span", { class: "more", text: `+${c.code.length - 1} lines` }) : null);
    const loc = el("div", { class: "dr-loc" }, pathEl(c.path, c.line),
      c.outdated ? el("span", { class: "outdated", title: "The commented lines changed after this comment was written" }, icon("history"), "outdated") : null,
      el("span", { class: "spacer" }));
    const art = el("article", { class: "dr-item" + (c.outdated ? " is-outdated" : "") + (opts.readOnly ? " read" : ""), "data-cid": c.id, "data-od-id": "review-comment-" + c.id }, loc, codeEl);
    const text = el("div", { class: "dr-text", text: c.body });
    art.append(text);
    if (!opts.readOnly) {
      art.tabIndex = 0; art.setAttribute("role", "button");
      art.setAttribute("aria-label", `${VIEWS[c.view].name}, ${c.path}:${c.line}: ${c.body}. Open in diff`);
      const go = () => opts.onNavigate && opts.onNavigate(c);
      art.addEventListener("click", e => { if (!e.target.closest("button, textarea")) go(); });
      art.addEventListener("keydown", e => { if (e.key === "Enter" && e.target === art) go(); });
      loc.append(el("span", { class: "dr-acts" },
        el("button", { class: "btn quiet icon sm", "aria-label": "Edit comment", title: "Edit", onclick: () => editInPlace(art, text, c, opts) }, icon("pencil")),
        el("button", { class: "btn quiet icon sm danger-q", "aria-label": "Delete comment", title: "Delete", onclick: () => opts.onChange && opts.onChange({ type: "delete", id: c.id }) }, icon("trash"))));
    }
    return art;
  }
  function editInPlace(art, text, c, opts) {
    const ta = el("textarea", { class: "dr-edit", "aria-label": "Edit comment" }); ta.value = c.body;
    const done = save => { if (save && ta.value.trim()) { c.body = ta.value.trim(); opts.onChange && opts.onChange({ type: "edit", id: c.id }); } else wrap.replaceWith(text); };
    const wrap = el("div", { class: "dr-editwrap" }, ta, el("div", { class: "row" },
      el("span", { class: "hint", text: "Ctrl/⌘+Enter to save · Esc to cancel" }), el("span", { class: "spacer" }),
      el("button", { class: "btn sm", onclick: () => done(false) }, "Cancel"), el("button", { class: "btn btn-primary sm", onclick: () => done(true) }, "Save")));
    ta.addEventListener("keydown", e => { if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) done(true); if (e.key === "Escape") { e.stopPropagation(); done(false); } });
    text.replaceWith(wrap); ta.focus();
  }

  /* Prompt block with framing label and Copy. opts: { framing, comments, overall, copied, label } */
  function renderPrompt(opts) {
    const wrap = el("section", { class: "dr-sec dr-preview", "data-od-id": "prompt-preview" });
    const pill = el("span", { class: "framing" });
    const pre = el("pre", { class: "dr-prompt", tabindex: "0", "aria-readonly": "true", "aria-label": "Prompt preview, read-only" });
    const copy = el("button", { class: "btn", "data-od-id": "copy-review" });
    const setCopy = on => { copy.textContent = ""; copy.append(icon(on ? "check" : "copy"), on ? "Copied" : "Copy review"); copy.classList.toggle("copied", on); };
    let text = "";
    function update(framing) {
      text = promptText(framing, opts.comments, opts.overall());
      pill.textContent = ""; pill.className = "framing " + framing;
      pill.append(icon(framing === "approve" ? "check" : "comment"), framing === "approve" ? "Agent receives: approval with notes" : "Agent receives: change request");
      pre.textContent = "";
      if (!text) { pre.classList.add("is-empty"); pre.append(el("span", { class: "empty", text: "Nothing to send. Approving now prints no prompt; the agent only sees that the review was approved." })); pill.hidden = true; copy.disabled = true; return; }
      pill.hidden = false; copy.disabled = false; pre.classList.remove("is-empty");
      const [first, ...rest] = text.split("\n");
      pre.append(el("span", { class: "lead " + framing, text: first }), "\n" + rest.join("\n"));
    }
    copy.addEventListener("click", () => {
      if (navigator.clipboard) navigator.clipboard.writeText(text).catch(() => {});
      setCopy(true); clearTimeout(copy._t); copy._t = setTimeout(() => setCopy(false), 2000);
    });
    setCopy(!!opts.copied);
    const note = el("span", { class: "hint", role: "status", "aria-live": "polite", text: opts.note || "Exactly what's printed to stdout. Copying doesn't end the review." });
    if (opts.copyTop) wrap.append(el("div", { class: "dr-sechead" }, el("span", { class: "label", text: opts.label || "Prompt preview" }), pill, el("span", { class: "spacer" }), copy), pre, el("div", { class: "dr-copyrow" }, note));
    else wrap.append(el("div", { class: "dr-sechead" }, el("span", { class: "label", text: opts.label || "Prompt preview" }), el("span", { class: "spacer" }), pill), pre,
      el("div", { class: "dr-copyrow" }, copy, note));
    update(opts.framing || "changes");
    return { el: wrap, update, text: () => text };
  }

  /* The drawer. opts: { framing, copied, discardOpen, empty, focusApprove, onClose, onNavigate, onFinish, staticFrame } */
  function renderDrawer(opts = {}) {
    const st = { comments: opts.empty ? [] : (opts.comments ? opts.comments.map(toItem) : REVIEW.comments), overall: opts.empty ? "" : REVIEW.overall };
    const root = el("aside", { class: "drawer" + (opts.staticFrame ? " static" : ""), role: "dialog", "aria-label": "Review", "data-od-id": "review-drawer" });
    function build() {
      root.textContent = "";
      const n = st.comments.length, views = new Set(st.comments.map(c => c.view)).size;
      const overall = el("textarea", { class: "dr-overall", id: "overall-" + Math.random().toString(36).slice(2, 7), placeholder: "Optional. Placed at the top of the prompt.", rows: "2" });
      overall.value = st.overall;
      const prompt = renderPrompt({ framing: opts.framing, comments: st.comments, overall: () => st.overall, copied: opts.copied });
      overall.addEventListener("input", () => { st.overall = overall.value; prompt.update(cur); syncButtons(); });
      let cur = opts.framing || "changes";

      const submit = el("button", { class: "btn" + (n ? " btn-primary" : ""), "data-od-id": "submit-review", onclick: () => opts.onFinish && opts.onFinish("changes") }, "Submit review");
      const approve = el("button", { class: "btn" + (n ? "" : " btn-primary") + (opts.focusApprove ? " kfocus-btn" : ""), "data-od-id": "approve-review", onclick: () => opts.onFinish && opts.onFinish(n ? "notes" : "approved") }, n ? `Approve with ${n} notes` : "Approve");
      const discard = el("button", { class: "btn quiet danger-q", "data-od-id": "discard-review", "aria-haspopup": "dialog", "aria-expanded": String(!!opts.discardOpen) }, icon("trash"), "Discard review");
      function syncButtons() { submit.disabled = !st.comments.length && !st.overall.trim(); submit.title = submit.disabled ? "Add a comment or an overall comment to request changes" : ""; }
      syncButtons();
      const preview = f => { cur = f; prompt.update(f); };
      if (n) {
        approve.addEventListener("mouseenter", () => preview("approve")); approve.addEventListener("focus", () => preview("approve"));
        approve.addEventListener("mouseleave", () => { if (document.activeElement !== approve) preview(opts.framing || "changes"); });
        approve.addEventListener("blur", () => preview(opts.framing || "changes"));
      }
      const pop = el("div", { class: "dr-pop", role: "dialog", "aria-label": "Discard this review?", hidden: !opts.discardOpen, "data-od-id": "discard-confirm" },
        el("b", { text: "Discard this review?" }),
        el("p", { text: n ? `The ${n} comments and the overall comment are deleted. The agent receives nothing, and llmvet exits as discarded.` : "The agent receives nothing, and llmvet exits as discarded." }),
        el("div", { class: "row" }, el("span", { class: "spacer" }),
          el("button", { class: "btn sm", onclick: () => { pop.hidden = true; discard.setAttribute("aria-expanded", "false"); discard.focus(); } }, "Keep review"),
          el("button", { class: "btn sm danger-o", onclick: () => opts.onFinish && opts.onFinish("discarded") }, "Discard review")));
      discard.addEventListener("click", () => { pop.hidden = !pop.hidden; discard.setAttribute("aria-expanded", String(!pop.hidden)); });

      root.append(
        el("header", { class: "dr-head" }, el("h2", { text: "Review" }), el("span", { class: "muted", text: n ? `${n} comments in ${views} views` : "No comments" }), el("span", { class: "spacer" }),
          el("span", { class: "kbd", title: "Toggle with R", text: "R" }),
          el("button", { class: "btn quiet icon sm", "aria-label": "Close review panel (Esc)", title: "Close  Esc", onclick: () => opts.onClose && opts.onClose() }, icon("x"))),
        el("div", { class: "dr-body" },
          el("section", { class: "dr-sec", "data-od-id": "overall-comment" }, el("label", { class: "label", for: overall.id, text: "Overall comment" }), overall),
          el("section", { class: "dr-sec", "data-od-id": "review-comments" }, el("div", { class: "dr-sechead" }, el("span", { class: "label", text: "Comments" }), el("span", { class: "mono muted", text: String(n) }), el("span", { class: "spacer" }), n ? el("span", { class: "hint", text: "Click a comment to open it in the diff" }) : null),
            renderGroups({ comments: st.comments, onNavigate: opts.onNavigate, onChange: ch => { if (ch.type === "delete") st.comments = st.comments.filter(c => c.id !== ch.id); opts.onChange && opts.onChange(ch, st.comments.find(c => c.id === ch.id)); build(); } })),
          prompt.el),
        el("footer", { class: "dr-foot" }, el("div", { class: "dr-discard" }, discard, pop), el("span", { class: "spacer" }), approve, submit));
      if (opts.focusApprove && n) preview("approve");
    }
    build();
    return root;
  }


  /* Inline comment composer (UX §4). Plain text only.
   * opts: { value, edit, line, range:[from,to], stale, confirm, focus, onSave(text), onCancel(), onReload() } */
  function composerEl(opts = {}) {
    const ta = el("textarea", { placeholder: "Leave a comment for the agent…", "aria-label": opts.range ? `Comment on lines ${opts.range[0]}–${opts.range[1]}` : "Comment", rows: "3" });
    ta.value = opts.value || "";
    const box = el("div", { class: "composer" + (opts.stale ? " is-stale" : ""), "data-od-id": "comment-composer" });
    const save = el("button", { class: "btn btn-primary sm", onclick: () => doSave() }, "Save");
    const cancelBtn = el("button", { class: "btn sm", onclick: () => cancel() }, "Cancel");
    const foot = el("div", { class: "cfoot" }, el("span", { class: "hint", text: "Ctrl/⌘+Enter to save · Esc to cancel" }), el("span", { class: "spacer" }), cancelBtn, save);
    const sync = () => { save.disabled = !ta.value.trim() || !!opts.stale; save.title = opts.stale ? "Reload to comment" : save.disabled ? "Write a comment first" : ""; };
    const doSave = () => { if (save.disabled) return; opts.onSave && opts.onSave(ta.value.trim()); };
    let confirmEl = null;
    const keep = () => { if (confirmEl) { confirmEl.replaceWith(foot); confirmEl = null; } ta.focus(); };
    const askDiscard = (quiet) => {
      if (confirmEl) return;
      confirmEl = el("div", { class: "cconfirm", role: "alertdialog", "aria-label": "Discard this comment?" },
        el("b", { text: "Discard this comment?" }), el("span", { class: "spacer" }),
        el("button", { class: "btn sm", onclick: keep }, "Keep editing"),
        el("button", { class: "btn sm danger-o", onclick: () => opts.onCancel && opts.onCancel() }, "Discard"));
      foot.replaceWith(confirmEl);
      if (!quiet) setTimeout(() => confirmEl && confirmEl.querySelector("button").focus({ preventScroll: true }), 0);
    };
    const cancel = () => {
      const dirty = ta.value.trim() && ta.value.trim() !== (opts.edit ? (opts.value || "").trim() : "");
      if (dirty) askDiscard(); else opts.onCancel && opts.onCancel();
    };
    ta.addEventListener("input", sync);
    box.addEventListener("keydown", e => {
      if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) { e.preventDefault(); doSave(); }
      if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); confirmEl ? keep() : cancel(); }
    });
    if (opts.stale) box.append(el("div", { class: "cstale", role: "status" }, icon("warn"),
      el("span", { text: "This view changed since you loaded it. Reload to comment." }),
      el("button", { class: "btn sm", onclick: () => opts.onReload && opts.onReload() }, icon("reload"), "Reload")));
    const where = opts.where || (opts.range ? `lines ${opts.range[0]}–${opts.range[1]}` : opts.line != null ? `line ${opts.line}` : null);
    if (opts.edit && where) box.append(el("div", { class: "crange" }, icon("pencil"), "Editing your comment on ", el("span", { class: "mono", text: where })));
    else if (opts.range) box.append(el("div", { class: "crange" }, "Commenting on ", el("span", { class: "mono", text: where })));
    box.append(ta, foot);
    sync();
    if (opts.confirm) askDiscard(opts.focus === false);
    if (opts.focus !== false) setTimeout(() => (opts.confirm ? null : ta.focus({ preventScroll: true })), 0);
    return box;
  }

  window.LLMVET_REVIEW = { REVIEW, VIEWS, ORDER, toItem, ordered, viewMeta, FIRST, promptText, renderDrawer, renderGroups, renderPrompt, composerEl, el, icon };
})();
