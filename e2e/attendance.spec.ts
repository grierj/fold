import { test } from "./fixtures";
import { expect, type Page } from "@playwright/test";
import { gate } from "./gates";

function daysAgo(n: number): string {
  return new Date(Date.now() - n * 24 * 3600 * 1000).toLocaleDateString("en-CA", { timeZone: "America/Boise" });
}

async function schedule(page: Page, title: string, day: string, hours: string) {
  await page.goto("/groups");
  await page.getByRole("link", { name: "Tuesday Bible Study" }).click();
  await page.getByRole("link", { name: "Schedule an event" }).click();
  await page.getByLabel("Title").fill(title);
  await page.getByLabel("Date", { exact: true }).fill(day);
  await page.getByLabel("Starts at").fill("12:00");
  await page.getByLabel("Hours").fill(hours);
  await page.getByLabel("Minutes").fill("0");
  await page.getByRole("button", { name: "Schedule it" }).click();
  await expect(page.getByText("Your event is scheduled.")).toBeVisible();
}

test.use({ site: "members" });

test("record attendance and visitors for a date in progress", async ({ adminPage: page }) => {
  await schedule(page, "Fall retreat", daysAgo(1), "72");
  await page.locator('a[href^="/dates/"]').first().click();
  await page.getByRole("button", { name: "Going", exact: true }).click();
  await expect(page.getByText("You're going. See you there!")).toBeVisible();
  await page.reload();
  await expect(page.getByText("Attendance hasn't been taken yet.")).toBeVisible();

  await page.getByRole("link", { name: "Take attendance" }).click();
  await expect(page.getByRole("heading", { name: "Take attendance" })).toBeVisible();
  const pat = page.getByRole("button", { name: "Pat Admin" });
  await expect(pat).toHaveAttribute("aria-pressed", "false");
  await gate(page, "attendance");
  await pat.click();
  await expect(pat).toHaveAttribute("aria-pressed", "true");
  await expect(page.getByText("Saved.").first()).toBeVisible();

  await page.getByLabel("Find someone by name").fill("Noor");
  await page.getByRole("button", { name: "Find", exact: true }).click();
  await expect(page.getByText("Noor Import")).toBeVisible();
  await gate(page, "attendance add someone");
  await page.getByRole("button", { name: "Add", exact: true }).click();
  await expect(page.getByRole("button", { name: "Noor Import" })).toHaveAttribute("aria-pressed", "true");

  await page.getByRole("button", { name: "One more visitor" }).click();
  await expect(page.getByLabel("Visitors", { exact: true })).toHaveValue("1");
  await page.getByRole("button", { name: "One more visitor" }).click();
  await expect(page.getByLabel("Visitors", { exact: true })).toHaveValue("2");
  await expect(page.locator("#visitors").getByText("Saved.")).toBeVisible();
  await gate(page, "attendance taken");

  await page.getByRole("link", { name: /^Fall retreat, / }).click();
  await expect(page.getByText("2 came · 2 visitors")).toBeVisible();
  await gate(page, "date attendance count");

  await schedule(page, "Harvest supper", daysAgo(2), "2");
  await expect(page.getByRole("heading", { name: "Recent dates" })).toBeVisible();
  await gate(page, "event recent dates");
});
