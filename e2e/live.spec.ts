import { expect, test } from "@playwright/test";
import { cspViolations, watchCSP } from "./gates";

// Exercises web/static/live.js with the real vendored htmx under strict CSP:
// 1. A wake arriving while a fragment GET is in-flight is never lost.
// 2. Typing into an input while a live GET is in-flight is never overwritten,
//    and blurring triggers the deferred catch-up refresh.
// 3. A solo POST suppresses its own echo via X-Live-V, while a no-op POST
//    followed by a remote wake still fetches the remote update.
// 4. An HTTP 429 on EventSource (readyState === CLOSED) retries and recovers.
test("live.js handles in-flight wakes, input edits, self-echoes, and 429 recovery", async ({ page }) => {
  await watchCSP(page);

  // Install a controllable fake EventSource before live.js runs so we can
  // deterministically drive SSE frames, 429 closures, and reconnects.
  await page.addInitScript(() => {
    const instances: any[] = [];
    (window as any).__liveES = instances;
    (window as any).__liveFailNext = false;
    class FakeEventSource {
      static CONNECTING = 0;
      static OPEN = 1;
      static CLOSED = 2;
      url: string;
      readyState = 0;
      closed = false;
      onopen: (() => void) | null = null;
      onerror: (() => void) | null = null;
      onmessage: ((e: { data: string }) => void) | null = null;
      constructor(url: string) {
        this.url = url;
        instances.push(this);
        queueMicrotask(() => {
          if (this.closed) return;
          if ((window as any).__liveFailNext) {
            (window as any).__liveFailNext = false;
            this.readyState = 2;
            this.onerror?.();
            return;
          }
          this.readyState = 1;
          this.onopen?.();
        });
      }
      emit(data: string) {
        if (!this.closed && this.readyState === 1) this.onmessage?.({ data });
      }
      close() {
        this.closed = true;
        this.readyState = 2;
      }
    }
    (window as any).EventSource = FakeEventSource;
  });

  // Intercept fragment GET and POST requests on /__live_test.
  let getCount = 0;
  let releasePendingGet: (() => void) | null = null;
  let holdNextGet = false;
  let nextGetVersion = 1;
  let nextGetValue = "9";
  let nextGetStatus = 200;
  let nextPostVersion: number | null = 5;

  await page.route("**/__live_test", async (route) => {
    const req = route.request();
    if (req.method() === "POST") {
      const headers: Record<string, string> = {};
      if (nextPostVersion !== null) headers["X-Live-V"] = String(nextPostVersion);
      await route.fulfill({
        status: 200,
        contentType: "text/html",
        headers,
        body: `<form id="live-post" method="post" hx-post="/__live_test" hx-target="this" hx-swap="outerHTML"><button type="submit">Save</button><span id="post-status">Saved.</span></form>`,
      });
      return;
    }
    getCount++;
    const status = nextGetStatus;
    const v = nextGetVersion;
    const val = nextGetValue;
    if (holdNextGet) {
      holdNextGet = false;
      await new Promise<void>((resolve) => {
        releasePendingGet = resolve;
      });
    }
    if (status !== 200) {
      await route.fulfill({ status, contentType: "text/plain", body: "unavailable" });
      return;
    }
    await route.fulfill({
      status: 200,
      contentType: "text/html",
      body: `<div id="live-box" data-live="/live/attendance/test" data-live-v="${v}" hx-get="/__live_test" hx-trigger="live" hx-swap="outerHTML"><span id="rev">rev-${v}</span><input id="visitor-count" type="number" value="${val}"><form id="live-post" method="post" hx-post="/__live_test" hx-target="this" hx-swap="outerHTML"><button type="submit">Save</button></form></div>`,
    });
  });

  await page.goto("/setup");
  await page.evaluate(() => {
    const box = document.createElement("div");
    box.id = "live-box";
    box.setAttribute("data-live", "/live/attendance/test");
    box.setAttribute("data-live-v", "0");
    box.setAttribute("hx-get", "/__live_test");
    box.setAttribute("hx-trigger", "live");
    box.setAttribute("hx-swap", "outerHTML");
    const rev = document.createElement("span");
    rev.id = "rev";
    rev.textContent = "rev-0";
    const input = document.createElement("input");
    input.id = "visitor-count";
    input.type = "number";
    input.value = "0";
    const form = document.createElement("form");
    form.id = "live-post";
    form.method = "post";
    form.setAttribute("hx-post", "/__live_test");
    form.setAttribute("hx-target", "this");
    form.setAttribute("hx-swap", "outerHTML");
    const btn = document.createElement("button");
    btn.type = "submit";
    btn.textContent = "Save";
    form.appendChild(btn);
    box.append(rev, input, form);
    document.body.appendChild(box);
    (window as any).htmx.process(box);
    document.dispatchEvent(new CustomEvent("htmx:afterSettle"));
  });

  await expect.poll(() => page.evaluate(() => (window as any).__liveES.length)).toBe(1);

  // 1. Wake during in-flight GET must not be lost.
  holdNextGet = true;
  nextGetVersion = 1;
  await page.evaluate(() => (window as any).__liveES[0].emit("1"));
  await expect.poll(() => getCount).toBe(1);
  // Deliver rev-2 wake while rev-1 GET is still held open.
  nextGetVersion = 2;
  await page.evaluate(() => (window as any).__liveES[0].emit("2"));
  releasePendingGet!();
  releasePendingGet = null;
  await expect(page.locator("#rev")).toHaveText("rev-2");
  expect(getCount).toBe(2);

  // 2. Typing into #visitor-count while a live GET is in-flight must NOT be overwritten;
  // blurring triggers the deferred catch-up refresh.
  holdNextGet = true;
  nextGetVersion = 3;
  nextGetValue = "9";
  await page.evaluate(() => (window as any).__liveES[0].emit("3"));
  await expect.poll(() => getCount).toBe(3);
  await page.locator("#visitor-count").focus();
  await page.locator("#visitor-count").fill("73");
  releasePendingGet!();
  releasePendingGet = null;
  await page.waitForTimeout(100);
  await expect(page.locator("#visitor-count")).toHaveValue("73");
  await expect(page.locator("#rev")).toHaveText("rev-2");
  await page.locator("#visitor-count").blur();
  await expect(page.locator("#rev")).toHaveText("rev-3");
  await expect(page.locator("#visitor-count")).toHaveValue("9");

  // 3a. Solo POST (v=3 -> X-Live-V=4) suppresses its own SSE echo (data: 4) so "Saved." stays.
  const getsBeforeSolo = getCount;
  nextPostVersion = 4;
  await page.locator("#live-post button").click();
  await expect(page.locator("#post-status")).toHaveText("Saved.");
  await page.evaluate(() => (window as any).__liveES[0].emit("4"));
  await page.waitForTimeout(100);
  expect(getCount).toBe(getsBeforeSolo);
  await expect(page.locator("#post-status")).toHaveText("Saved.");

  // 3b. No-op POST (omits X-Live-V) followed by a remote wake (data: 5) STILL fetches rev-5.
  nextPostVersion = null;
  nextGetVersion = 5;
  await page.locator("#live-post button").click();
  await expect(page.locator("#post-status")).toHaveText("Saved.");
  await page.evaluate(() => (window as any).__liveES[0].emit("5"));
  await expect(page.locator("#rev")).toHaveText("rev-5");

  // 4. HTTP 429 (EventSource.CLOSED) triggers automatic retry and recovers.
  await page.evaluate(() => {
    (window as any).__liveFailNext = true;
    const cur = (window as any).__liveES.at(-1);
    cur.readyState = 2;
    cur.onerror?.();
  });
  // First retry fails (429), second retry opens cleanly and catches up.
  nextGetVersion = 6;
  await expect.poll(() => page.evaluate(() => (window as any).__liveES.at(-1)?.readyState), { timeout: 10_000 }).toBe(1);
  await expect(page.locator("#rev")).toHaveText("rev-6");

  // 5. Server restart resetting topic version from 6 -> 0 fetches ONCE and does not loop.
  nextGetVersion = 0;
  const getsBeforeRestart = getCount;
  await page.evaluate(() => (window as any).__liveES.at(-1).emit("0"));
  await expect(page.locator("#rev")).toHaveText("rev-0");
  await page.waitForTimeout(150);
  expect(getCount).toBe(getsBeforeRestart + 1);

  // 6. Failed fragment GET (503) backs off instead of retry-storming.
  const getsBefore503 = getCount;
  nextGetStatus = 503;
  nextGetVersion = 1;
  await page.evaluate(() => (window as any).__liveES.at(-1).emit("1"));
  await page.waitForTimeout(300);
  expect(getCount).toBe(getsBefore503 + 1);
  nextGetStatus = 200;

  expect(await cspViolations(page)).toEqual([]);
});
