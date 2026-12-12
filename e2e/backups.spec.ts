import { execFileSync } from "node:child_process";
import { once } from "node:events";
import { writeFileSync } from "node:fs";
import { request } from "node:http";
import { join } from "node:path";
import { expect, type Page } from "@playwright/test";
import { test } from "./fixtures";
import { gate } from "./gates";
import { signInAdmin } from "./session";

test.use({ site: "admin" });

async function review(page: Page, dir: string) {
  execFileSync("../bin/fold", ["backup"], { env: { ...process.env, DATA_DIR: dir } });
  await page.goto("/admin/settings");
  await page.getByRole("link", { name: "View backups" }).click();
  await page.getByRole("link", { name: "Review backup" }).click();
  await page.getByRole("checkbox", { name: "I understand", exact: false }).check();
}

test("pause the site, restore the selected backup and sign everyone out", async ({ adminPage: page, dataDir, baseURL, browser }) => {
  await review(page, dataDir);
  await gate(page, "restore backup");
  const visitor = await browser.newPage({ baseURL });
  const profile = await page.context().newPage();
  await profile.goto("/profile");
  const form = profile.locator('form[action="/profile/name"]');
  await form.getByRole("textbox").fill("Pat After Backup");
  await form.getByRole("button").click();
  await expect(form.getByRole("textbox")).toHaveValue("Pat After Backup");

  // A connected live page must not keep the restore waiting indefinitely.
  const stream = await profile.evaluateHandle(() => new Promise<EventSource>((resolve, reject) => {
    const stream = new EventSource("/live/export");
    stream.onopen = () => resolve(stream);
    stream.onerror = () => {
      stream.close();
      reject(new Error("The live stream did not open"));
    };
  }));

  // Hold an admitted HTTP request at the body read until we see the pause.
  const pending = request(new URL("/signin", baseURL), {
    method: "POST",
    headers: { Expect: "100-continue", "Content-Type": "application/x-www-form-urlencoded", "Content-Length": 1, Cookie: "csrf=" + "a".repeat(43) },
  });
  const admitted = once(pending, "continue");
  pending.on("response", (r) => r.resume());
  pending.flushHeaders();
  await admitted;
  try {
    await page.getByRole("button", { name: "Restore this backup" }).click();
    await expect(page.getByRole("heading", { name: "We’ll be right back" })).toBeVisible();
    await expect.poll(() => stream.evaluate(s => s.readyState === EventSource.CLOSED)).toBe(true);
    const response = await visitor.goto("/calendar");
    expect(response?.status()).toBe(503);
    await expect(visitor.getByRole("heading", { name: "We’ll be right back" })).toBeVisible();
    expect(response?.headers()["cache-control"]).toBe("no-store");
    expect(response?.headers()["retry-after"]).toBe("3");
    const upload = await visitor.request.post("/admin/settings/logo", { data: Buffer.alloc(70000) });
    expect(upload.status()).toBe(503);
    await form.getByRole("textbox").fill("Pat During Restore");
    const rejected = profile.waitForResponse(r => r.request().method() === "POST" && r.url().endsWith("/profile/name"));
    await form.getByRole("button").click();
    expect((await rejected).status()).toBe(503);
    await expect(profile.getByText("Your changes weren’t saved.", { exact: false })).toBeVisible();
    await gate(page, "restore maintenance");
  } finally {
    pending.end("x");
  }
  await expect(page.getByRole("heading", { name: "Backup restored" })).toBeVisible({ timeout: 15000 });
  await expect(page.getByRole("banner").getByRole("link", { name: "Cloverdale Church of God" })).toBeVisible();
  await expect(visitor.getByRole("heading", { name: "We’ll be right back" })).toHaveCount(0, { timeout: 15000 });
  await expect(visitor).toHaveURL(/\/calendar$/);
  await expect(profile).toHaveURL(new URL("/", baseURL).href, { timeout: 15000 });
  expect((await profile.goto("/admin/settings"))?.status()).toBe(404);
  expect((await visitor.goto("/admin/backups/result"))?.status()).toBe(404);
  await signInAdmin(page, "pat@cloverdale.example");
  await page.goto("/profile");
  await expect(page.locator('form[action="/profile/name"]').getByRole("textbox")).toHaveValue("Pat Admin");
  await visitor.close();
});

test("a damaged backup leaves the existing site and session available", async ({ adminPage: page, dataDir }) => {
  await review(page, dataDir);
  const name = new URL(page.url()).pathname.split("/").pop();
  writeFileSync(join(dataDir, "backups", name + ".db"), "damaged backup");
  await page.getByRole("button", { name: "Restore this backup" }).click();
  await expect(page.getByRole("heading", { name: "We couldn’t restore the backup" })).toBeVisible({ timeout: 15000 });
  await expect(page.getByRole("banner").getByRole("button", { name: "Sign out" })).toBeVisible();
  await page.getByRole("link", { name: "Back to backups" }).click();
  await expect(page.getByRole("heading", { name: "Backups", exact: true })).toBeVisible();
});
