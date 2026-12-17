// Wakes [data-live] htmx fragments via SSE, pausing in background tabs.
(() => {
  if (typeof EventSource !== "function") return;
  const sources = new Map(),
    seen = new Map(),
    pending = new Map(),
    dirty = new WeakSet(),
    requests = new WeakMap(),
    liveGets = new WeakSet();
  const retries = new Map();
  let delay = 2000;
  const on = (t, f, c) => document.addEventListener(t, f, c);
  const fragments = (url) =>
    [...document.querySelectorAll("[data-live]")].filter(
      (e) => !url || e.getAttribute("data-live") === url,
    );
  const busy = (el) =>
    !!el.querySelector("dialog[open], details[open][data-live-hold]") ||
    !!(
      document.activeElement &&
      el.contains(document.activeElement) &&
      /^(INPUT|TEXTAREA|SELECT)$/.test(document.activeElement.tagName)
    );
  // Keep the latest revision while a form is active or a request is in flight.
  const flush = (url) => {
    if (retries.has(url) || pending.get(url)) return;
    const wanted = seen.get(url) || 0;
    for (const el of fragments(url))
      if (!busy(el) && (dirty.has(el) || wanted > Number(el.getAttribute("data-live-v") || 0))) {
        dirty.delete(el);
        el.dispatchEvent(new CustomEvent("live"));
      }
  };
  const mark = (url) => {
    for (const el of fragments(url)) dirty.add(el);
    flush(url);
  };
  const closeAll = () => {
    for (const timer of retries.values()) clearTimeout(timer);
    retries.clear();
    for (const source of sources.values()) source.close();
    sources.clear();
  };
  // A dropped stream and a failed refresh may need recovery at the same time.
  // Keep the retry for each URL independent, and never replay a form submission.
  const backoff = (url) => {
    if (retries.has(url)) return;
    const timer = setTimeout(() => {
      retries.delete(url);
      delay = Math.min(delay * 2, 60000);
      sync(false);
      flush(url);
    }, delay);
    retries.set(url, timer);
  };
  const sync = (catchUp) => {
    if (document.visibilityState === "hidden") return closeAll();
    const wanted = new Map();
    for (const el of fragments()) {
      const url = el.getAttribute("data-live") || "";
      if (url.startsWith("/live/") && !wanted.has(url))
        wanted.set(url, el.getAttribute("data-live-v") || "");
    }
    for (const [url, source] of sources)
      if (!wanted.has(url)) {
        source.close();
        sources.delete(url);
        seen.delete(url);
      }
    for (const [url, version] of wanted) {
      if (!sources.has(url) && !retries.has(url)) {
        let dropped = false;
        const source = new EventSource(version ? url + "?v=" + encodeURIComponent(version) : url);
        source.onopen = () => {
          delay = 2000;
          if (dropped) {
            dropped = false;
            seen.delete(url);
            mark(url);
          }
        };
        source.onerror = () => {
          dropped = true;
          if (source.readyState === 2) {
            source.close();
            sources.delete(url);
            backoff(url);
            mark(url);
          }
        };
        source.onmessage = (e) => {
          const revision = Number(e.data) || 0;
          seen.set(url, revision);
          if (!revision) mark(url);
          else flush(url);
        };
        sources.set(url, source);
      }
      if (catchUp) mark(url);
    }
  };
  const resume = () =>
    queueMicrotask(() => {
      for (const url of sources.keys()) flush(url);
    });
  on("htmx:beforeRequest", (e) => {
    const detail = e.detail,
      url =
        detail?.elt instanceof Element
          ? detail.elt.closest("[data-live]")?.getAttribute("data-live")
          : "";
    if (url) {
      pending.set(url, (pending.get(url) || 0) + 1);
      requests.set(detail.xhr, url);
      if (detail.requestConfig?.triggeringEvent?.type === "live") liveGets.add(detail.xhr);
    }
  });
  on("htmx:beforeSwap", (e) => {
    const detail = e.detail,
      el = detail?.target;
    if (
      liveGets.has(detail?.xhr) &&
      el instanceof Element &&
      el.hasAttribute("data-live") &&
      busy(el)
    ) {
      detail.shouldSwap = false;
      dirty.add(el);
    }
  });
  on("htmx:afterRequest", (e) => {
    const detail = e.detail,
      url = requests.get(detail?.xhr);
    if (!url) return;
    requests.delete(detail.xhr);
    pending.set(url, Math.max(0, (pending.get(url) || 1) - 1));
    if (!detail.successful) {
      backoff(url);
      // After a restart the revision may be zero. Comparing versions alone
      // cannot tell us that the failed refresh is still needed.
      const status = detail.xhr.status;
      if (liveGets.has(detail.xhr) && (!status || status === 429 || status >= 500)) {
        mark(url);
      }
      return;
    }
    delay = 2000;
    const version = Number(detail.xhr.getResponseHeader("X-Live-V") || 0);
    // Suppress our own echo only if no other change intervened.
    if (version)
      for (const el of fragments(url))
        if (version === Number(el.getAttribute("data-live-v") || 0) + 1)
          el.setAttribute("data-live-v", String(version));
    resume();
  });
  on("htmx:afterSettle", () => {
    sync(false);
    resume();
  });
  on("focusout", resume);
  on("close", resume, true);
  on("toggle", resume, true);
  on("visibilitychange", () => sync(document.visibilityState === "visible"));
  window.addEventListener("pagehide", closeAll);
  sync(false);
})();
