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

  await page.getByRole("region", { name: "Date tools" }).getByRole("link", { name: "Take attendance" }).click();
  await expect(page.getByRole("heading", { name: "Take attendance" })).toBeVisible();
  const pat = page.getByRole("button", { name: "Pat Admin" });
  await expect(pat).toHaveAttribute("aria-pressed", "false");
  const tally = page.locator("#tally");
  await expect(tally).toContainText("0 here");
  await gate(page, "attendance");
  await pat.click();
  await expect(pat).toHaveAttribute("aria-pressed", "true");
  await expect(page.getByText("Saved.", { exact: true }).first()).toBeVisible();
  await expect(page.locator(".attendance-row").filter({ has: pat }).getByRole("status")).toHaveCSS("transition-duration", "0.16s");

  await expect(tally).toContainText("1 here");
  await page.getByRole("link", { name: "Add someone" }).click();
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
  await expect(page.locator("#visitors").getByText("Saved.", { exact: true })).toBeVisible();
  await expect(tally).toContainText("4 here");
  await gate(page, "attendance taken");

  // The filter survives a refresh from another leader and never narrows the count.
  const filter = page.getByLabel("Filter this list by name");
  await filter.fill("nOOr");
  await expect(pat).toBeHidden();
  await expect(tally).toContainText("4 here");
  const other = await page.context().newPage();
  await other.goto(page.url());
  await other.getByRole("button", { name: "Pat Admin" }).click();
  await expect(tally).toContainText("3 here");
  await expect(filter).toHaveValue("nOOr");
  await expect(pat).toBeHidden();
  await expect(page.getByRole("button", { name: "Noor Import" })).toBeVisible();
  await other.close();
  await filter.fill("nobody");
  await expect(page.getByText("No matching names.", { exact: false })).toBeVisible();
  await gate(page, "attendance no match");
  await page.getByRole("button", { name: "Clear" }).click();
  await expect(filter).toBeFocused();
  await expect(pat).toHaveAttribute("aria-pressed", "false");
  await pat.click();
  await expect(tally).toContainText("4 here");

  // Entering a draft or losing a response must not inflate the total.
  const visitors = page.getByLabel("Visitors", { exact: true });
  await visitors.fill("7");
  await expect(tally).toContainText("4 here");
  await page.route("**/attendance/visitors", route => route.abort(), { times: 1 });
  await visitors.press("Tab");
  await expect(page.getByRole("alert")).toContainText("couldn't confirm");
  await expect(tally).toContainText("4 here");
  await gate(page, "attendance offline");
  await page.getByRole("link", { name: "Reload attendance" }).click();
  await expect(visitors).toHaveValue("2");
  await expect(tally).toContainText("4 here");

  // A validation redirect should never flash or announce a network failure.
  await page.evaluate(() => document.addEventListener("htmx:afterRequest", () => {
    if (!document.getElementById("attendance-error")?.hidden) sessionStorage.setItem("falseAlarm", "yes");
  }));
  await visitors.fill("501");
  await visitors.press("Tab");
  await expect(page.locator("#attendance-feedback .notice-warning")).toContainText("Enter how many visitors came, from 0 to 500.");
  expect(await page.evaluate(() => sessionStorage.getItem("falseAlarm"))).toBeNull();
  await expect(tally).toContainText("4 here");

  await page.getByRole("link", { name: /^Fall retreat, / }).click();
  await expect(page.getByText("2 came · 2 visitors")).toBeVisible();
  await gate(page, "date attendance count");

  await schedule(page, "Harvest supper", daysAgo(2), "2");
  await expect(page.getByRole("heading", { name: "Recent dates" })).toBeVisible();
  await gate(page, "event recent dates");
});

test.describe("a busy gathering", () => {
  test.use({ site: "roster" });

  test("check in and save visitors without JavaScript", async ({ adminPage, browser }) => {
    const page = await browser.newPage({ javaScriptEnabled: false, storageState: await adminPage.context().storageState() });
    await page.goto(new URL("/dates/abcdefghijklmnopqrstuvwxyz/attendance", adminPage.url()).href);
    await expect(page.getByLabel("Filter this list by name")).toBeHidden();
    await page.getByRole("button", { name: "Member 01" }).click();
    await expect(page.locator("#tally")).toContainText("1 here");
    await page.getByLabel("Visitors", { exact: true }).fill("3");
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await expect(page.locator("#tally")).toContainText("4 here");
    await page.close();
  });

  test("mark 30 people on a phone and recover a lost visitor response", async ({ adminPage: page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto("/dates/abcdefghijklmnopqrstuvwxyz");
    await page.getByRole("link", { name: "Take attendance" }).click();
    const names = page.locator("#attendees").getByRole("button");
    await expect(names).toHaveCount(30);
    for (let i = 0; i < 30; i++) {
      await names.nth(i).click();
      await expect(names.nth(i)).toHaveAttribute("aria-pressed", "true");
    }
    const tally = page.locator("#tally");
    await expect(tally).toBeInViewport();
    await expect(tally).toContainText("30 here");
    // The server committed the step before the connection dropped.
    await page.route("**/attendance/visitors", async route => {
      await route.fetch();
      await route.abort();
    }, { times: 1 });
    await page.getByRole("button", { name: "One more visitor" }).click();
    await expect(page.getByRole("alert")).toBeFocused();
    await page.getByRole("link", { name: "Reload attendance" }).click();
    await expect(tally).toContainText("31 here");
    await expect(page.getByLabel("Visitors", { exact: true })).toHaveValue("1");
  });
});
