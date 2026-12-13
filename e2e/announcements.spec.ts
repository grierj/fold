import { test } from "./fixtures";
import { openHouse } from "./events";
import { expect } from "@playwright/test";
import { gate } from "./gates";

function weekAhead(): string {
  const d = new Date();
  d.setDate(d.getDate() + 7);
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
}

test.use({ site: "group" });

test("preview, schedule and publish announcements", async ({ adminPage: page }) => {
  await openHouse(page);
  await page.goto("/groups");
  await page.getByRole("link", { name: "Tuesday Bible Study" }).first().click();
  await page.getByRole("link", { name: "Write to the group" }).click();
  await expect(page.getByRole("heading", { name: "Write to Tuesday Bible Study" })).toBeVisible();
  await gate(page, "composer");
  await page.getByRole("button", { name: "Preview" }).click();
  await expect(page.getByText("Check these, then try again")).toBeVisible();
  await gate(page, "composer errors");

  await page.getByLabel("Subject").fill("Snacks this week");
  await page.getByLabel("Message").fill("Hi everyone,\nbring a snack to share.\n\nThe sign-up sheet is at https://example.org/snacks.");
  await page.getByRole("button", { name: "Preview" }).click();
  await expect(page.getByRole("heading", { name: "Who it will reach" })).toBeVisible();
  await expect(page.getByRole("link", { name: "https://example.org/snacks" })).toHaveAttribute("rel", "noopener noreferrer");
  await gate(page, "composer preview");
  await page.getByRole("button", { name: "Send a test to me" }).click();
  await expect(page.getByText("A test is on its way")).toBeVisible();

  await page.locator("summary", { hasText: "Send later" }).click();
  await page.getByLabel("Date", { exact: true }).fill(weekAhead());
  await page.getByLabel("Time", { exact: true }).fill("09:00");
  await page.getByRole("button", { name: "Schedule it" }).click();
  await expect(page.getByText("Your announcement is scheduled.")).toBeVisible();
  await gate(page, "announcement scheduled");
  await page.getByRole("button", { name: "Cancel it" }).click();
  await expect(page.getByRole("dialog")).toBeVisible();
  await gate(page, "announcement cancel dialog");
  await page.getByRole("dialog").getByRole("button", { name: "Keep it" }).click();
  await page.getByRole("link", { name: "Change it" }).click();
  await expect(page.getByRole("heading", { name: "Change your announcement" })).toBeVisible();
  await gate(page, "composer edit");

  await page.goto("/groups");
  await page.getByRole("link", { name: "Tuesday Bible Study" }).first().click();
  await page.getByRole("link", { name: "Write to the group" }).click();
  await page.getByLabel("Subject").fill("Room change tonight");
  await page.getByLabel("Message").fill("We're in Room 6 tonight, by the kitchen.");
  await page.getByRole("button", { name: "Send now" }).click();
  await expect(page.getByRole("heading", { name: "Room change tonight" })).toBeVisible();
  await gate(page, "announcement page");

  await page.goto("/groups");
  await page.getByRole("link", { name: "Tuesday Bible Study" }).first().click();
  await expect(page.getByRole("link", { name: "Room change tonight" })).toBeVisible();
  await gate(page, "group announcements");

  await page.goto("/");
  await expect(page.getByRole("link", { name: "Snacks this week" })).toHaveCount(0);
  await gate(page, "home with announcements");
  await page.getByRole("link", { name: "Room change tonight" }).click();
  await expect(page.getByRole("heading", { name: "Room change tonight" })).toBeVisible();

  await page.goto("/admin/events");
  await page.locator("main ul a").first().click();
  await page.getByRole("link", { name: "Write to the people signed up" }).click();
  await expect(page.getByLabel("Going")).toBeChecked();
  await expect(page.getByLabel("Maybe")).toBeChecked();
  await expect(page.getByLabel("On the waitlist")).toBeChecked();
  await gate(page, "composer event");

  await page.goto("/admin/requests");
  await page.getByRole("navigation", { name: "Admin" }).getByRole("link", { name: "Announcements" }).click();
  await expect(page.getByRole("link", { name: "Snacks this week" })).toBeVisible();
  await gate(page, "announcements list");
});
