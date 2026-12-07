/* D12: review list at "/". Every review the service holds; open first, newest first. */
(function () {
  const { el, icon } = window.LLMVET_REVIEW;
  const PAGE = window.LLMVET_PAGE || {};
  const TRUST = { host: { name: "host", trusted: true }, sandboxes: { name: "sandboxes", trusted: false } };
  const ROWS = PAGE.empty ? [] : [
    { repo: "llmvet", branch: "sandbox/new-ux", scope: "uncommitted changes", scopeText: true, src: "host", claim: "host", state: "open", isNew: true, n: 0, opened: "just now", href: "review-dark.html" },
    { repo: "payments-api", branch: "agent/oauth-refresh", scope: "main..", src: "sandboxes", claim: "sandbox-oauth-1", state: "open", conn: "connected", n: (window.LLMVET_DATA || { comments: [] }).comments.length, opened: "25 min ago", href: "review-dark.html" },
    { repo: "payments-api", branch: "agent/rate-limit", scope: "main..", src: "sandboxes", claim: "sandbox-ratelimit-2", state: "open", conn: "disconnected", n: 2, opened: "1 h ago", href: "review-state-disconnected.html" },
    { repo: "payments-api", branch: "agent/oauth-refresh", scope: "@{upstream}..", src: "host", claim: "host", state: "changes", n: 4, opened: "yesterday", href: "review-done-changes.html" },
    { repo: "llmvet", branch: "main", scope: "v0.4.0..", src: "host", claim: "host", state: "approved", n: 0, opened: "3 days ago", href: "review-done-approved.html" },
    { repo: "payments-api", branch: "agent/webhooks", scope: "main..", src: "sandboxes", claim: "sandbox-webhooks-1", state: "discarded", n: 1, opened: "4 days ago", href: "#" },
  ];
  const open = ROWS.filter(r => r.state === "open");
  document.title = open.length ? `(${open.length}) llmvet` : "llmvet";

  function stateCell(r) {
    const S = {
      open: r.isNew ? ["dot-new", "Open", "new review"] : r.conn === "connected" ? ["dot-on", "Open", "connected"] : ["dot-off", "Open", "disconnected"],
      changes: ["comment", "Changes requested", "finished"],
      approved: ["check", "Approved", "finished"],
      discarded: ["x", "Discarded", "no prompt sent"],
    }[r.state];
    const mark = S[0].startsWith("dot") ? el("span", { class: "sdot " + S[0], "aria-hidden": "true" }) : icon(S[0]);
    return el("td", { class: "c-state" }, el("span", { class: "st" }, mark, el("span", null, el("b", { text: S[1] }), r.isNew ? el("span", { class: "newtag", text: "new" }) : null)), el("span", { class: "sub", text: S[2] }));
  }
  function row(r, k) {
    const t = TRUST[r.src];
    const label = `${r.repo}, ${r.branch}, ${r.scope}: ${r.state === "open" ? "open" : r.state}`;
    return el("tr", { class: "rrow" + (r.isNew ? " is-new" : "") + (r.state === "discarded" ? " is-discarded" : ""), "data-od-id": `review-row-${k}` },
      stateCell(r),
      el("td", { class: "c-repo" }, el("a", { class: "rowlink", href: r.href, "aria-label": `Open review: ${label}` }, r.repo)),
      el("td", { class: "c-branch" }, el("span", { class: "mono" }, icon("branch"), r.branch)),
      el("td", { class: "c-scope" }, el("span", { class: r.scopeText ? "" : "mono", text: r.scope })),
      el("td", { class: "c-src" }, el("span", { class: "trust " + (t.trusted ? "trusted" : "untrusted"), title: t.trusted ? "Credential host: runs on this machine" : "Credential sandboxes: runs in the agent's environment; everything it sends is untrusted" },
        icon(t.trusted ? "sig" : "shield"), `${t.name} · ${t.trusted ? "trusted" : "untrusted"}`),
        el("span", { class: "sub claimrow", title: "Host label reported by the client itself; not verified" }, r.claim, el("span", { class: "claim", text: "claimed" }))),
      el("td", { class: "c-n" + (r.n ? "" : " zero") }, r.n ? [icon("comment"), String(r.n)] : "0"),
      el("td", { class: "c-time", text: r.opened }));
  }
  const root = document.getElementById("list");
  const head = el("div", { class: "rl-head" }, el("h1", { text: "Reviews" }),
    ROWS.length ? el("span", { class: "muted", text: `${ROWS.length} reviews · ${open.length} open` }) : null, el("span", { class: "spacer" }),
    ROWS.length ? el("span", { class: "muted", text: "Open first, then finished; newest first" }) : null);
  root.append(head);
  if (!ROWS.length) {
    const cmd = el("div", { class: "cmdblock" }, el("code", null, el("span", { class: "muted", "aria-hidden": "true", text: "$ " }), "llmvet"), copyBtn("llmvet"));
    root.append(el("section", { class: "state-panel rl-empty", "data-od-id": "reviews-empty" }, el("span", { class: "ic", "aria-hidden": "true" }, icon("empty", "i")),
      el("h2", { text: "No reviews yet." }), el("p", null, "Run ", el("span", { class: "mono", text: "llmvet" }), " in a repository to start one."), el("div", { class: "rl-cmd" }, cmd)));
    return;
  }
  const table = el("table", { class: "rtable", "data-od-id": "reviews-table" },
    el("thead", null, el("tr", null, ...["State", "Repository", "Branch", "Scope", "Source", "Comments", "Opened"].map(h => el("th", { scope: "col", class: "label", text: h })))));
  const groups = [["Open", open], ["Finished and discarded", ROWS.filter(r => r.state !== "open")]];
  let k = 0;
  for (const [g, list] of groups) {
    const tb = el("tbody", { "data-od-id": "reviews-" + g.split(" ")[0].toLowerCase() }, el("tr", { class: "grow" }, el("th", { colspan: "7", scope: "rowgroup" }, g, el("span", { class: "mono muted", text: " " + list.length }))));
    list.forEach(r => tb.append(row(r, k++)));
    table.append(tb);
  }
  root.append(table);

  function copyBtn(text) {
    const b = el("button", { class: "btn sm", "aria-label": "Copy command" });
    const set = on => { b.textContent = ""; b.append(icon(on ? "check" : "copy"), on ? "Copied" : "Copy"); };
    b.addEventListener("click", () => { navigator.clipboard && navigator.clipboard.writeText(text).catch(() => {}); set(true); setTimeout(() => set(false), 2000); });
    set(false); return b;
  }
})();
