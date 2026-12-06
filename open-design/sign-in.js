(function () {
  const b = document.getElementById("copyCmd");
  const set = on => { b.querySelector("use").setAttribute("href", on ? "#i-check" : "#i-copy"); b.querySelector("span").textContent = on ? "Copied" : "Copy"; };
  b.addEventListener("click", () => { navigator.clipboard && navigator.clipboard.writeText("llmvet open").catch(() => {}); set(true); setTimeout(() => set(false), 2000); });
})();
