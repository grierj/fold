import { expect, type Page } from "@playwright/test";
import { giveCode } from "./totp";

async function newest(page: Page, to: string, kind: "l" | "invite" | "g") {
  await page.goto("/dev/outbox");
  const item = page.locator("li", { hasText: `To ${to} ·` }).filter({ hasText: `/${kind}/` }).first();
  if (!(await item.count())) return "";
  const text = await item.locator("[data-outbox-text]").innerText();
  return text.match(new RegExp(`http://[^\\s]+/${kind}/[A-Za-z0-9_-]{43}`))?.[0] ?? "";
}

// The outbox is a snapshot. Reload it on each attempt while the mail job runs.
export async function latestLink(page: Page, to: string, kind: "l" | "invite" | "g" = "l", previous = "") {
  let link = "";
  await expect.poll(async () => {
    link = await newest(page, to, kind);
    return link !== "" && link !== previous;
  }, { timeout: 10_000, message: `new /${kind}/ link for ${to}` }).toBe(true);
  return link;
}

export async function signIn(page: Page, email: string) {
  const before = await newest(page, email, "l");
  await page.goto("/signin");
  await page.getByLabel("Email").fill(email);
  await page.getByRole("button", { name: "Email me a sign-in link" }).click();
  await expect(page.getByRole("heading", { name: "Check your email" })).toBeVisible();
  const link = await latestLink(page, email, "l", before);
  await page.goto(link);
  return link;
}

export async function signInAdmin(page: Page, email: string) {
  await signIn(page, email);
  await page.goto("/second-factor?next=%2F");
  await giveCode(page, email);
  await expect(page).toHaveURL(/\/$/);
}
