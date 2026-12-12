import { test } from "./fixtures";
import { expect } from "@playwright/test";
import { cspViolations, watchCSP } from "./gates";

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

  // Finishing the request while someone types should defer the refresh until blur.
  holdNextGet = true;
  nextGetVersion = 3;
  nextGetValue = "9";
  await page.evaluate(() => (window as any).__liveES[0].emit("3"));
  await expect.poll(() => getCount).toBe(3);
  await page.locator("#visitor-count").focus();
  await page.locator("#visitor-count").fill("73");
  await page.evaluate(() => {
    (window as any).requestFinished = new Promise<void>(resolve => {
      document.addEventListener("htmx:afterRequest", () => resolve(), { once: true });
    });
  });
  releasePendingGet!();
  releasePendingGet = null;
  await page.evaluate(() => (window as any).requestFinished);
  await expect(page.locator("#visitor-count")).toHaveValue("73");
  await expect(page.locator("#rev")).toHaveText("rev-2");
  await page.locator("#visitor-count").blur();
  await expect(page.locator("#rev")).toHaveText("rev-3");
  await expect(page.locator("#visitor-count")).toHaveValue("9");

  // An echo of our own save should leave the confirmation visible.
  const getsBeforeSolo = getCount;
  nextPostVersion = 4;
  await page.locator("#live-post button").click();
  await expect(page.locator("#post-status")).toHaveText("Saved.");
  await page.evaluate(() => (window as any).__liveES[0].emit("4"));
  await expect(page.locator("#live-box")).toHaveAttribute("data-live-v", "4");
  expect(getCount).toBe(getsBeforeSolo);
  await expect(page.locator("#post-status")).toHaveText("Saved.");

  // A no-op save has no version. The next change belongs to another user.
  nextPostVersion = null;
  nextGetVersion = 5;
  const saved = page.waitForResponse(response =>
    response.url().endsWith("/__live_test") && response.request().method() === "POST"
  );
  await page.locator("#live-post button").click();
  await expect(page.locator("#post-status")).toHaveText("Saved.");
  await saved;
  await page.evaluate(() => (window as any).__liveES[0].emit("5"));
  await expect(page.locator("#rev")).toHaveText("rev-5");

  // A closed stream must reconnect even if the first retry also fails.
  await page.evaluate(() => {
    (window as any).__liveFailNext = true;
    const cur = (window as any).__liveES.at(-1);
    cur.readyState = 2;
    cur.onerror?.();
  });
  nextGetVersion = 6;
  await expect.poll(() => page.evaluate(() => (window as any).__liveES.at(-1)?.readyState), { timeout: 10_000 }).toBe(1);
  await expect(page.locator("#rev")).toHaveText("rev-6");

  // A server restart resets the revision to zero.
  nextGetVersion = 0;
  const getsBeforeRestart = getCount;
  await page.evaluate(() => (window as any).__liveES.at(-1).emit("0"));
  await expect(page.locator("#rev")).toHaveText("rev-0");
  await expect(page.locator("#live-box")).not.toHaveClass(/htmx-settling/);
  expect(getCount).toBe(getsBeforeRestart + 1);

  // Retry a failed refresh even when the new revision is lower than the old one.
  const getsBefore503 = getCount;
  nextGetStatus = 503;
  nextGetVersion = 1;
  await page.evaluate(() => (window as any).__liveES.at(-1).emit("1"));
  await expect.poll(() => getCount).toBe(getsBefore503 + 1);
  nextGetStatus = 200;
  await expect(page.locator("#rev")).toHaveText("rev-1", { timeout: 8000 });
  expect(getCount).toBe(getsBefore503 + 2);

  nextGetStatus = 503;
  nextGetVersion = 0;
  const failed = page.waitForResponse(r => r.url().endsWith("/__live_test") && r.status() === 503);
  await page.evaluate(() => (window as any).__liveES.at(-1).emit("0"));
  await failed;
  nextGetStatus = 200;
  await expect(page.locator("#rev")).toHaveText("rev-0", { timeout: 8000 });
  expect(getCount).toBe(getsBefore503 + 4);
  expect(await cspViolations(page)).toEqual([]);
});
