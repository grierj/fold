import { expect, type Page } from "@playwright/test";

export function day(weekday: number): string {
  const now = new Date();
  const d = new Date(Date.UTC(now.getFullYear(), now.getMonth(), now.getDate() + 7));
  while (d.getUTCDay() !== weekday) d.setUTCDate(d.getUTCDate() + 1);
  return d.toISOString().slice(0, 10);
}

export async function openHouse(page: Page) {
  const saturday = day(6);
  await page.goto("/admin/events");
  await page.getByRole("link", { name: "Schedule a church-wide event" }).first().click();
  await page.getByLabel("Title").fill("Open house");
  await page.getByLabel("Date", { exact: true }).fill(saturday);
  await page.getByLabel("Starts at").fill("10:00");
  await page.locator("summary", { hasText: "More options" }).click();
  await page.getByLabel("Public").check();
  await page.getByRole("button", { name: "Schedule it" }).click();
  await expect(page.getByText("Your event is scheduled.")).toBeVisible();
  return saturday;
}
