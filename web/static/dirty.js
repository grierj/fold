// Warns before leaving a form with unsaved edits (DEC-98).
(() => {
  const dirty = new WeakSet();
  const mark = (e) => {
    const form = e.target instanceof Element ? e.target.closest("form[data-dirty]") : null;
    if (form) dirty.add(form);
  };
  document.addEventListener("input", mark);
  document.addEventListener("change", mark);
  document.addEventListener("submit", (e) => {
    if (e.target instanceof HTMLFormElement) dirty.delete(e.target);
  });
  window.addEventListener("beforeunload", (e) => {
    for (const form of document.querySelectorAll("form[data-dirty]")) {
      if (dirty.has(form)) {
        e.preventDefault();
        return;
      }
    }
  });
})();
