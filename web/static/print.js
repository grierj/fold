// The recovery codes' Print button. Without this script there is no
// button, and the browser's own menu prints the page.
(() => {
  const row = document.getElementById("print-row");
  const button = document.getElementById("print");
  if (!row || !button || typeof window.print !== "function") return;
  row.hidden = false;
  button.addEventListener("click", () => window.print());
})();
