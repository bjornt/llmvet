/* D6 variants: Copy confirmed, Discard confirmation, no comments. Both themes. */
(function () {
  const { renderDrawer, el } = window.LLMVET_REVIEW;
  const V = [
    { n: "A", t: "Copy review → Copied", d: "Scrolled to the preview. The button shows Copied for 2 s and the review stays open; copying is not finishing.", o: { copied: true }, scroll: "preview" },
    { n: "B", t: "Discard review: confirmation", d: "A popover anchored to the button. Keep review is the safe default; Discard is outlined in the danger colour. Closing the tab never discards.", o: { discardOpen: true }, scroll: "end" },
    { n: "C", t: "No comments", d: "Submit is disabled (there is nothing to act on), so Approve becomes primary. Writing an overall comment re-enables Submit.", o: { empty: true } },
  ];
  for (const grid of document.querySelectorAll("[data-sheet]")) {
    for (const v of V) {
      const frame = el("div", { class: "vframe" }, renderDrawer({ ...v.o, staticFrame: true }));
      grid.append(el("figure", { class: "state", "data-od-id": `drawer-variant-${v.n}-${grid.dataset.sheet}` },
        el("figcaption", null, el("span", { class: "chip", text: v.n }), el("b", { text: v.t }), el("span", { text: v.d })), frame));
      requestAnimationFrame(() => {
        const body = frame.querySelector(".dr-body");
        if (v.scroll === "preview") body.scrollTop = frame.querySelector('[data-od-id="prompt-preview"]').offsetTop - body.offsetTop - 12;
        if (v.scroll === "end") body.scrollTop = body.scrollHeight;
      });
    }
  }
})();
