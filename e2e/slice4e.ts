import { expect, type Page } from "@playwright/test";
import { gate } from "./gates";
import { giveCode } from "./totp";

// Slice 4, milestone 5: exports, through the gates. Runs in slice 2's
// session after milestone 4, as Pat. He downloads his own data from his
// profile, then asks for the church's, giving his code again first if it
// was a while ago; the page shows the download once the job has built it,
// and a second press after the download says it has gone.

const pat = "pat@cloverdale.example";

export async function slice4m5(page: Page) {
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
}
