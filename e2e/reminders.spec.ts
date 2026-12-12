import { test } from "./fixtures";
import { openHouse } from "./events";
import { expect } from "@playwright/test";
import { gate } from "./gates";

test.use({ site: "admin" });

test("change the reminder for a church event", async ({ adminPage: page }) => {
  await openHouse(page);
  await page.goto("/admin/events");
  await page.locator("main ul a").first().click();
  await page.locator("summary", { hasText: "More" }).click();
  await page.getByRole("link", { name: "Edit the event" }).click();
  await page.locator("summary", { hasText: "More options" }).click();
  const choice = page.getByLabel("Reminder email");
  await expect(choice).toBeVisible();
  await expect(choice).toHaveValue("1d");
  await gate(page, "event form reminder");
  await choice.selectOption({ label: "2 hours before" });
  await page.getByRole("button", { name: "Save" }).click();
  await expect(page.getByText("Saved.")).toBeVisible();
  await expect(page.getByText("People coming get a reminder email 2 hours before each date.")).toBeVisible();
  await gate(page, "event reminder");
});
