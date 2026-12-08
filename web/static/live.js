// Wakes [data-live] htmx fragments via SSE, pausing in background tabs.
(() => {
  if (typeof EventSource !== "function") return;
  const sources = new Map(), seen = new Map(), pend = new Map(), dirty = new WeakSet(), reqs = new WeakMap(), liveGets = new WeakSet();
  let retry = 0, delay = 2000;
  const on = (t, f, c) => document.addEventListener(t, f, c);
  const els = (u) => [...document.querySelectorAll("[data-live]")].filter((e) => !u || e.getAttribute("data-live") === u);
  const busy = (el) => !!el.querySelector("dialog[open]") || !!(document.activeElement && el.contains(document.activeElement) && /^(INPUT|TEXTAREA|SELECT)$/.test(document.activeElement.tagName));
  const flush = (u) => {
    if ((pend.get(u) || 0) > 0) return;
    const want = seen.get(u) || 0;
    for (const el of els(u)) if (!busy(el) && (dirty.has(el) || want > Number(el.getAttribute("data-live-v") || 0))) { dirty.delete(el); el.dispatchEvent(new CustomEvent("live")); }
  };
  const mark = (u) => { for (const el of els(u)) dirty.add(el); flush(u); };
  const closeAll = () => { clearTimeout(retry); for (const es of sources.values()) es.close(); sources.clear(); };
  const backoff = (fn) => { clearTimeout(retry); retry = setTimeout(() => { delay = Math.min(delay * 2, 60000); fn(); }, delay); };
  const sync = (catchUp) => {
    if (document.visibilityState === "hidden") return closeAll();
    const want = new Map();
    for (const el of els()) { const u = el.getAttribute("data-live") || ""; if (u.startsWith("/live/") && !want.has(u)) want.set(u, el.getAttribute("data-live-v") || ""); }
    for (const [u, es] of sources) if (!want.has(u)) { es.close(); sources.delete(u); seen.delete(u); }
    for (const [u, v] of want) {
      if (!sources.has(u)) {
        let dropped = false;
        const es = new EventSource(v ? u + "?v=" + encodeURIComponent(v) : u);
        es.onopen = () => { delay = 2000; if (dropped) { dropped = false; seen.delete(u); mark(u); } };
        es.onerror = () => { dropped = true; if (es.readyState === 2) { es.close(); sources.delete(u); backoff(() => sync(true)); } };
        es.onmessage = (e) => { const n = Number(e.data) || 0; seen.set(u, n); if (!n) mark(u); else flush(u); };
        sources.set(u, es);
      }
      if (catchUp) mark(u);
    }
  };
  const resume = () => queueMicrotask(() => { for (const u of sources.keys()) flush(u); });
  on("htmx:beforeRequest", (e) => { const d = e.detail, u = d?.elt instanceof Element ? d.elt.closest("[data-live]")?.getAttribute("data-live") : ""; if (u) { pend.set(u, (pend.get(u) || 0) + 1); reqs.set(d.xhr, u); if (d.requestConfig?.triggeringEvent?.type === "live") liveGets.add(d.xhr); } });
  on("htmx:beforeSwap", (e) => { const d = e.detail, el = d?.target; if (liveGets.has(d?.xhr) && el instanceof Element && el.hasAttribute("data-live") && busy(el)) { d.shouldSwap = false; dirty.add(el); } });
  on("htmx:afterRequest", (e) => {
    const d = e.detail, u = reqs.get(d?.xhr); if (!u) return;
    reqs.delete(d.xhr); pend.set(u, Math.max(0, (pend.get(u) || 1) - 1));
    if (!d.successful) return backoff(resume);
    delay = 2000;
    const v = Number(d.xhr.getResponseHeader("X-Live-V") || 0);
    if (v) for (const el of els(u)) if (v === Number(el.getAttribute("data-live-v") || 0) + 1) el.setAttribute("data-live-v", String(v));
    resume();
  });
  on("htmx:afterSettle", () => { sync(false); resume(); });
  on("focusout", resume); on("close", resume, true); on("visibilitychange", () => sync(document.visibilityState === "visible"));
  window.addEventListener("pagehide", closeAll); sync(false);
})();
