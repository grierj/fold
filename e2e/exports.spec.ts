import { test } from "./fixtures";
import { expect } from "@playwright/test";
import { gate } from "./gates";
import { giveCode } from "./totp";

const pat = "pat@cloverdale.example";

test.use({ site: "admin" });

test("download personal and church data", async ({ adminPage: page }) => {
  await page.goto("/profile");
  await expect(page.getByRole("heading", { name: "Your data" })).toBeVisible();
  await gate(page, "profile your data");
  const [mine] = await Promise.all([page.waitForEvent("download"), page.getByRole("button", { name: "Download my data" }).click()]);
  expect(mine.suggestedFilename()).toBe("fold-my-data.zip");

  await page.goto("/admin/settings");
  await page.getByRole("link", { name: "Download the church's data" }).click();
  await expect(page.getByRole("heading", { name: "The church's data" })).toBeVisible();
  await gate(page, "admin export");
  await page.getByRole("button", { name: "Download the church's data" }).click();
  const again = page.getByRole("heading", { name: "Enter your code again" });
  const ready = page.getByText("Ready to download");
  await expect(again.or(ready).or(page.getByText("Putting it together now."))).toBeVisible();
  if (await again.isVisible()) {
    await giveCode(page, pat);
    await expect(page.getByRole("heading", { name: "The church's data" })).toBeVisible();
    await page.getByRole("button", { name: "Download the church's data" }).click();
  }
  await expect(ready).toBeVisible({ timeout: 20_000 });
  await gate(page, "admin export ready");
  const download = page.getByRole("button", { name: "Download", exact: true });
  const [church] = await Promise.all([page.waitForEvent("download"), download.click()]);
  expect(church.suggestedFilename()).toBe("fold-church-data.zip");

  await download.click();
  await expect(page.getByText("It's no longer here: it was downloaded")).toBeVisible();
  await gate(page, "admin export gone");
});
