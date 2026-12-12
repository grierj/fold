import { test } from "./fixtures";
import { expect, type Page } from "@playwright/test";
import { gate, watchCSP } from "./gates";
import { latestLink, signIn } from "./session";
import { giveCode, setUp, wrongCode } from "./totp";

const pat = "pat@cloverdale.example";
const ivy = "ivy@example.org";

async function ivysPage(page: Page) {
  await page.goto("/admin/people?q=ivy%40example.org");
  await page.getByRole("link", { name: "Ivy Admin" }).click();
}

test.use({ site: "admin" });

test("enroll, lock and reset a second administrator", async ({ adminPage: page, browser }) => {
  await page.goto("/admin/second-factor");
  await expect(page.getByText("You have 10 of 10 left.")).toBeVisible();
  await gate(page, "admin authenticator app");

  await page.goto("/admin/requests");
  await page.getByLabel("Their name").fill("Ivy Admin");
  await page.getByLabel("Their email").fill(ivy);
  await page.getByLabel("They are 18 or older").check();
  await page.getByRole("button", { name: "Send the invitation" }).click();
  const ivyLink = await latestLink(page, ivy, "invite");
  const first = await (await browser.newContext()).newPage();
  await watchCSP(first);
  await first.goto(ivyLink);
  await first.getByLabel("I am 18 or older").check();
  await first.getByRole("button", { name: "Accept the invitation" }).click();
  await expect(first.getByRole("heading", { name: /^Good (morning|afternoon|evening), Ivy Admin$/ })).toBeVisible();

  await ivysPage(page);
  await page.getByRole("button", { name: "Make an admin" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Make an admin" }).click();
  await expect(page.getByText("They're an administrator now")).toBeVisible();
  await expect(page.getByText("They haven't set up their authenticator app yet.")).toBeVisible();

  // Being made an admin signed her out. Signed in again, she sets hers up
  // from the first admin page she opens.
  await first.goto("/profile");
  await expect(first).toHaveURL(/\/signin$/);
  await signIn(first, ivy);
  await first.goto("/admin/requests");
  await expect(first.getByRole("heading", { name: "Set up your authenticator app" })).toBeVisible();
  await setUp(first, ivy);
  await first.getByRole("link", { name: "I've saved them, continue" }).click();
  await expect(first.getByRole("heading", { name: "Account requests" })).toBeVisible();

  // Signed in in another browser, which is not remembered, her first admin page
  // asks for the code.
  const second = await (await browser.newContext()).newPage();
  await watchCSP(second);
  await signIn(second, ivy);
  await second.goto("/admin/people");
  await expect(second.getByRole("heading", { name: "Enter your code" })).toBeVisible();
  await gate(second, "authenticator code");
  await second.getByRole("link", { name: "Use a recovery code instead" }).click();
  await expect(second.getByLabel("Recovery code")).toBeVisible();
  await gate(second, "authenticator recovery code");
  await second.getByRole("link", { name: "Use your authenticator app instead" }).click();
  for (let i = 0; i < 4; i++) {
    await second.getByLabel("Code", { exact: true }).fill(wrongCode(ivy));
    await second.getByRole("button", { name: "Continue" }).click();
    await expect(second.getByText("That code didn't work.")).toBeVisible();
  }
  await gate(second, "authenticator code wrong");
  await second.getByLabel("Code", { exact: true }).fill(wrongCode(ivy));
  await second.getByRole("button", { name: "Continue" }).click();
  await expect(second.getByText("Code entry is paused", { exact: true })).toBeVisible();
  // Near midnight the lock ends tomorrow, and the time has the day's name.
  await expect(second.getByText(/You can try again after (\w+ at )?\d+:\d\d (am|pm)\./)).toBeVisible();
  await gate(second, "authenticator locked");

  // Pat resets it, giving his own code again first if it was a while ago.
  await ivysPage(page);
  await expect(page.getByRole("heading", { name: "Authenticator app" })).toBeVisible();
  if (await page.getByRole("link", { name: "Reset their authenticator app" }).isVisible()) {
    await page.getByRole("link", { name: "Reset their authenticator app" }).click();
    await expect(page.getByRole("heading", { name: "Enter your code again" })).toBeVisible();
    await gate(page, "authenticator code again");
    await giveCode(page, pat);
  }
  await gate(page, "admin person authenticator app");
  await page.getByRole("button", { name: "Reset their authenticator app" }).click();
  await expect(page.getByRole("dialog", { name: "Reset Ivy Admin's authenticator app?" })).toBeVisible();
  await gate(page, "admin person reset authenticator app dialog");
  await page.getByRole("dialog").getByRole("button", { name: "Reset their authenticator app" }).click();
  await expect(page.getByText("Reset. They've been signed out everywhere")).toBeVisible();
  await gate(page, "admin person authenticator app reset");
  await first.goto("/profile");
  await expect(first).toHaveURL(/\/signin$/);

  await page.getByRole("button", { name: "Remove as admin" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Remove as admin" }).click();
  await expect(page.getByText("They're no longer an administrator")).toBeVisible();
});
