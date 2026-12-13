// The roster is already on this page. Keep filtering local and count all
// saved marks, even when the corresponding names are filtered out.
(() => {
  const byID = (id) => document.getElementById(id);
  const filter = byID("roster-filter");
  const applyFilter = () => {
    const term = filter.value.trim().toLowerCase();
    const rows = byID("attendees").querySelectorAll("li[data-name]");
    let matches = 0;
    for (const row of rows) {
      row.hidden = !row.dataset.name.toLowerCase().includes(term);
      if (!row.hidden) matches++;
    }
    byID("filter-controls").hidden = !rows.length && !term;
    byID("no-match").hidden = !rows.length || matches > 0;
  };
  filter.addEventListener("input", applyFilter);
  byID("clear-filter").addEventListener("click", () => {
    filter.value = "";
    applyFilter();
    filter.focus();
  });

  const setCount = (id, n) => {
    const count = byID(id);
    if (count.textContent !== String(n)) count.textContent = n;
  };
  const refresh = () => {
    applyFilter();
    const marked = byID("attendees").querySelectorAll('[aria-pressed="true"]').length;
    // Typing a new number isn't a save. Use the last server response.
    const visitors = Number(byID("visitor-count").defaultValue);
    setCount("marked-count", marked);
    setCount("visitor-total", visitors);
    setCount("total", marked + visitors);
  };
  document.addEventListener("htmx:afterSwap", refresh);
  window.addEventListener("pageshow", refresh);
  refresh();

  // A lost response can mean a successful write. Never replay a stepper tap.
  document.addEventListener("htmx:beforeRequest", ({ detail }) => {
    if (detail.requestConfig.verb !== "post") return;
    byID("attendance-feedback")?.remove();
    const saved = detail.target.querySelector(".status-line");
    if (saved) saved.textContent = "";
  });
  document.addEventListener("htmx:afterRequest", ({ detail }) => {
    if (detail.requestConfig.verb !== "post" || detail.successful) return;
    // Redirects and refreshes carry their own validation or access response.
    if (detail.xhr.getResponseHeader("HX-Redirect") || detail.xhr.getResponseHeader("HX-Refresh")) return;
    const error = byID("attendance-error");
    error.hidden = false;
    error.focus();
  });
})();
