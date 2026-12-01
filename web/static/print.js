(() => {
  const row = document.getElementById("print-row");
  const button = document.getElementById("print");
  if (!row || !button || typeof window.print !== "function") return;
  row.hidden = false;
  button.addEventListener("click", () => window.print());
})();
