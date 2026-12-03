// Progressive fallback for HTML Invoker Commands (commandfor/command) on
// older browsers such as Safari < 26.2 (iOS 17/18) and Firefox < 144.
(() => {
  if ("commandForElement" in HTMLButtonElement.prototype) return;
  document.addEventListener("click", (e) => {
    const btn = e.target instanceof Element ? e.target.closest("button[commandfor][command]") : null;
    if (!btn || btn.disabled) return;
    const target = document.getElementById(btn.getAttribute("commandfor") || "");
    if (!(target instanceof HTMLDialogElement)) return;
    const cmd = btn.getAttribute("command");
    if (cmd === "show-modal" && !target.open) target.showModal();
    else if (cmd === "close" && target.open) target.close();
  });
})();
