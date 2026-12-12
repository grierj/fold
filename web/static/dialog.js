// Browsers without native invoker commands still need confirmation dialogs.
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
