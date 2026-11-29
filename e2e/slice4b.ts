import { expect, type Browser, type Page } from "@playwright/test";
import { gate, watchCSP } from "./gates";
import { signIn } from "./session";
import { giveCode, setUp, wrongCode } from "./totp";

// Slice 4, milestone 2: the admins' second factor, through the gates. Runs
// in slice 2's session after milestone 1, as Pat, who set his up in
// slice 0. Ivy, invited by Pat, is made an admin and sets hers up; a second
// browser of hers is asked for the code and locked out by wrong ones; Pat
// resets it and removes her as an admin. Pat is never locked: the lock is
// per account, in memory. Ivy is new because the sign-in form's limits
// for Sam's address are spent by now.

const pat = "pat@cloverdale.example";
const ivy = "ivy@example.org";

async function ivysPage(page: Page) {
  await page.goto("/admin/people?q=ivy%40example.org");
  await page.getByRole("link", { name: "Ivy Admin" }).click();
}

export async function slice4m2(page: Page, browser: Browser) {
  await page.goto("/admin/second-factor");
  await expect(page.getByText("You have 10 of 10 left.")).toBeVisible();
  await gate(page, "admin second factor");

  await page.goto("/admin/requests");
  await page.getByLabel("Their name").fill("Ivy Admin");
  await page.getByLabel("Their email").fill(ivy);
  await page.getByLabel("They are 18 or older").check();
  await page.getByRole("button", { name: "Send the invitation" }).click();
  await page.goto("/dev/outbox");
  const text = await page.locator("li", { hasText: `To ${ivy}` }).filter({ hasText: "/invite/" }).first().locator("[data-outbox-text]").innerText();
  const first = await (await browser.newContext()).newPage();
  await watchCSP(first);
  await first.goto(text.match(/http:\/\/[^\s]+\/invite\/[A-Za-z0-9_-]{43}/)![0]);
  await first.getByLabel("I am 18 or older").check();
  await first.getByRole("button", { name: "Accept the invitation" }).click();
  await expect(first.getByRole("heading", { name: /^Good (morning|afternoon|evening), Ivy Admin$/ })).toBeVisible();

  await ivysPage(page);
  await page.getByRole("button", { name: "Make an admin" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Make an admin" }).click();
  await expect(page.getByText("They're an administrator now")).toBeVisible();
  await expect(page.getByText("They haven't set up their authenticator app yet.")).toBeVisible();

  // Ivy sets hers up from the first admin page she opens.
  await first.goto("/admin/requests");
  await expect(first.getByRole("heading", { name: "Set up your authenticator app" })).toBeVisible();
  await setUp(first, ivy);
  await first.getByRole("link", { name: "I've saved them, continue" }).click();
  await expect(first.getByRole("heading", { name: "Account requests" })).toBeVisible();

  // Signed in on another device, her first admin page asks for the code.
  const second = await (await browser.newContext()).newPage();
  await watchCSP(second);
  await signIn(second, ivy);
  await second.goto("/admin/people");
  await expect(second.getByRole("heading", { name: "Enter your code" })).toBeVisible();
  await gate(second, "second factor code");
  await second.getByRole("link", { name: "Use a recovery code instead" }).click();
  await expect(second.getByLabel("Recovery code")).toBeVisible();
  await gate(second, "second factor recovery code");
  await second.getByRole("link", { name: "Use your authenticator app instead" }).click();
  for (let i = 0; i < 4; i++) {
    await second.getByLabel("Code", { exact: true }).fill(wrongCode(ivy));
    await second.getByRole("button", { name: "Continue" }).click();
    await expect(second.getByText("That code didn't work.")).toBeVisible();
  }
  await gate(second, "second factor code wrong");
  await second.getByLabel("Code", { exact: true }).fill(wrongCode(ivy));
  await second.getByRole("button", { name: "Continue" }).click();
  await expect(second.getByText("Code entry is paused", { exact: true })).toBeVisible();
  await expect(second.getByText(/You can try again after \d+:\d\d (am|pm)\./)).toBeVisible();
  await gate(second, "second factor locked");

  // Pat resets it, giving his own code again first if it was a while ago.
  await ivysPage(page);
  await expect(page.getByRole("heading", { name: "Second factor" })).toBeVisible();
  if (await page.getByRole("link", { name: "Reset their second factor" }).isVisible()) {
    await page.getByRole("link", { name: "Reset their second factor" }).click();
    await expect(page.getByRole("heading", { name: "Enter your code again" })).toBeVisible();
    await gate(page, "second factor code again");
    await giveCode(page, pat);
  }
  await gate(page, "admin person second factor");
  await page.getByRole("button", { name: "Reset their second factor" }).click();
  await expect(page.getByRole("dialog", { name: "Reset Ivy Admin's second factor?" })).toBeVisible();
  await gate(page, "admin person reset second factor dialog");
  await page.getByRole("dialog").getByRole("button", { name: "Reset their second factor" }).click();
  await expect(page.getByText("Reset. They've been signed out everywhere")).toBeVisible();
  await gate(page, "admin person second factor reset");
  await first.goto("/profile");
  await expect(first).toHaveURL(/\/signin$/);

  await page.getByRole("button", { name: "Remove as admin" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Remove as admin" }).click();
  await expect(page.getByText("They're no longer an administrator")).toBeVisible();
}
