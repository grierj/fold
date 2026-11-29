import { expect, type Page } from "@playwright/test";
import { giveCode } from "./totp";

// Signing in by the emailed link, read from the development outbox.

export async function latestLink(page: Page, to: string): Promise<string> {
  await page.goto("/dev/outbox");
  const item = page.locator("li", { hasText: `To ${to}` }).filter({ hasText: "/l/" }).first();
  if ((await item.count()) === 0) return "";
  const text = await item.locator("[data-outbox-text]").innerText();
  return text.match(/http:\/\/[^\s]+\/l\/[A-Za-z0-9_-]{43}/)![0];
}

// signIn waits for a link newer than any already in the outbox, so it
// never opens one used before.
export async function signIn(page: Page, email: string) {
  const before = await latestLink(page, email);
  await page.goto("/signin");
  await page.getByLabel("Email").fill(email);
  await page.getByRole("button", { name: "Email me a sign-in link" }).click();
  await expect(page.getByRole("heading", { name: "Check your email" })).toBeVisible();
  let link = "";
  await expect.poll(async () => (link = await latestLink(page, email)), { timeout: 10_000 }).not.toBe(before);
  await page.goto(link);
}

// signInAdmin signs an admin in and gives their authenticator app's code, so
// the admin pages open.
export async function signInAdmin(page: Page, email: string) {
  await signIn(page, email);
  await page.goto("/second-factor?next=%2F");
  await giveCode(page, email);
  await expect(page).toHaveURL(/\/$/);
}
