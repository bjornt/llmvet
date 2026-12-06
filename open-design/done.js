/* D8: finished review pages. Read-only, rendered from the stored review, so a
 * reload shows the same page (UX §5.7, §5.10). */
(function () {
  const { REVIEW, promptText, renderGroups, renderPrompt, el, icon } = window.LLMVET_REVIEW;
  const kind = (window.LLMVET_PAGE || {}).done || "changes";
  const n = REVIEW.comments.length;
  const K = {
    changes: { h: `Changes requested · ${n} comments`, ic: "comment", framing: "changes",
      delivered: true, sub: "llmvet printed the prompt below to the agent's stdout and exited." },
    approved: { h: "Approved", ic: "check", framing: null, delivered: true, sub: "llmvet exited with approval. No comments, so no prompt was printed." },
    notes: { h: `Approved with ${n} notes`, ic: "check", framing: "approve", delivered: false,
      sub: "It changes to Delivered when the agent's llmvet collects the review. You can close this tab." },
  }[kind];
  const root = document.getElementById("done");
  const col = el("div", { class: "done-col" });
  root.append(col);

  col.append(el("a", { class: "done-back", href: "index.html", "data-od-id": "back-to-reviews" }, icon("arrow"), "All reviews"));

  const delivery = K.delivered
    ? el("div", { class: "delivery", role: "status", "data-od-id": "delivery-status" }, icon("check", "i"), el("span", { text: "Delivered to the agent" }), el("span", { class: "sub", text: "at 14:32" }))
    : el("div", { class: "delivery pending", role: "status", "data-od-id": "delivery-status" }, el("span", { class: "dot", "aria-hidden": "true" }), el("span", { text: "Waiting for the agent's llmvet to collect it" }));
  col.append(el("section", { class: "done-status", "data-od-id": "finish-status", "aria-labelledby": "doneH" },
    el("span", { class: "ic", "aria-hidden": "true" }, icon(K.ic, "i")),
    el("h1", { id: "doneH", text: K.h }),
    el("div", { class: "meta" }, "Review of ", el("span", { class: "mono", text: REVIEW.scope }), " on ", el("span", { class: "mono", text: REVIEW.branch }),
      " · finished today at 14:32 · ", el("span", { class: "mono", text: "/r/7k3q2m" })),
    el("div", null, delivery, el("div", { class: "meta", style: "margin-top: var(--space-1); margin-left: 22px", text: K.sub }))));

  if (K.framing) {
    const p = renderPrompt({ framing: K.framing, comments: REVIEW.comments, overall: () => REVIEW.overall,
      label: K.delivered ? "Prompt sent to the agent" : "Prompt for the agent",
      note: "Copy it if the harness lost stdout.", copyTop: true });
    p.el.classList.add("done-sec");
    col.append(p.el);

    col.append(el("section", { class: "done-sec", "data-od-id": "comment-summary", "aria-label": "Comments" },
      el("div", { class: "dr-sechead" }, el("span", { class: "label", text: K.framing === "approve" ? "Notes" : "Comments" }), el("span", { class: "mono muted", text: String(n) }),
        el("span", { class: "spacer" }), el("span", { class: "hint", text: "Read-only" })),
      el("article", { class: "dr-item read is-overall", "data-od-id": "overall-summary" },
        el("div", { class: "dr-loc" }, el("span", { class: "chip ui", text: "Overall" })), el("div", { class: "dr-text", text: REVIEW.overall })),
      el("div", { style: "height: var(--space-3)" }),
      renderGroups({ comments: REVIEW.comments, readOnly: true })));
  } else {
    col.append(el("p", { class: "done-sec muted", style: "font-size: var(--text-xs)", text: "No comments or overall comment were written in this review." }));
  }
  document.title = `${K.h} · payments-api · llmvet`;
})();
