import { test } from "./fixtures";
import { expect } from "@playwright/test";
import { gate, watchCSP } from "./gates";
import { signIn } from "./session";
import { giveCode } from "./totp";

const pat = "pat@cloverdale.example";
const noor = "noor@example.org";

test.use({ site: "members" });

test("erase another account and your own", async ({ adminPage: page, browser }) => {
  await page.goto("/admin/people?q=una%40example.org");
  await page.getByRole("link", { name: "Una Asker" }).click();
  await expect(page.getByRole("heading", { name: "Delete this person" })).toBeVisible();
  const ask = page.getByRole("link", { name: "Delete this person" });
  if (await ask.isVisible()) {
    await ask.click();
    await giveCode(page, pat);
    await expect(page.getByRole("heading", { name: "Delete this person" })).toBeVisible();
  }
  await gate(page, "admin person delete");
  await page.getByRole("button", { name: "Delete this person" }).click();
  await expect(page.getByRole("dialog")).toBeVisible();
  await gate(page, "admin person delete dialog");
  await page.getByRole("dialog").getByRole("button", { name: "Delete this person" }).click();
  await expect(page.getByText("They're erased from the site")).toBeVisible();
  await expect(page.getByRole("link", { name: "Una Asker" })).toHaveCount(0);
  await gate(page, "admin person deleted");

  const noorPage = await (await browser.newContext()).newPage();
  await watchCSP(noorPage);
  await signIn(noorPage, noor);
  await noorPage.goto("/profile");
  await noorPage.getByRole("link", { name: "Delete my account" }).click();
  await expect(noorPage.getByRole("heading", { name: "Delete your account" })).toBeVisible();
  await expect(noorPage.getByText("What you sent through the site stays in the church's sealed record")).toBeVisible();
  await gate(noorPage, "profile delete");
  await noorPage.getByLabel("Type your name to confirm").fill("Noor");
  await noorPage.getByRole("button", { name: "Delete my account" }).click();
  await expect(noorPage.getByText("Type your name as it shows on your profile.")).toBeVisible();
  await gate(noorPage, "profile delete error");
  await noorPage.getByLabel("Type your name to confirm").fill("Noor Import");
  await noorPage.getByRole("button", { name: "Delete my account" }).click();
  await expect(noorPage.getByRole("heading", { name: "Your account is deleted" })).toBeVisible();
  await gate(noorPage, "profile deleted");
});
