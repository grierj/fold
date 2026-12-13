import { day, openHouse } from "./events";
import { test } from "./fixtures";
import { expect } from "@playwright/test";
import { gate } from "./gates";
test.use({ site: "group" });

// springForward is the second Sunday of next March, when Boise's clocks
// skip from 2:00 to 3:00 am.
function springForward(): string {
  const now = new Date();
  const d = new Date(Date.UTC(now.getFullYear() + 1, 2, 1));
  while (d.getUTCDay() !== 0) d.setUTCDate(d.getUTCDate() + 1);
  d.setUTCDate(d.getUTCDate() + 7);
  return d.toISOString().slice(0, 10);
}

test("schedule, reschedule and cancel a weekly series", async ({ adminPage: page }) => {

  await page.goto("/groups");
  await page.getByRole("link", { name: "Tuesday Bible Study" }).click();
  await expect(page.getByRole("heading", { name: "Coming up" })).toBeVisible();
  const tools = page.getByRole("navigation", { name: "Group tools" });
  await expect(tools.getByRole("link", { name: "Write to the group" })).toBeVisible();
  await expect(tools.getByRole("link", { name: "Schedule an event" })).toBeVisible();
  await gate(page, "group nothing scheduled");
  await page.getByRole("link", { name: "Schedule an event" }).click();
  await expect(page.getByRole("heading", { name: "Schedule an event" })).toBeVisible();
  await gate(page, "event form");
  await page.getByRole("button", { name: "Schedule it" }).click();
  await expect(page.getByText("Check these, then try again")).toBeVisible();
  const review = page.getByRole("region", { name: "Check the details" });
  await expect(review).toContainText("Only the group's members and admins can see it.");
  await expect(review).toContainText("No limit");
  await expect(review).toContainText("1 day before");
  await gate(page, "event form errors");

  await page.getByLabel("Title").fill("Early prayer");
  await page.getByLabel("Date", { exact: true }).fill(springForward());
  await page.getByLabel("Starts at").fill("02:30");
  await page.getByLabel("Every month").check();
  await expect(review).toContainText("2nd Sunday of each month");
  const until = page.getByLabel("Last date (optional)");
  await until.fill("2000-01-01");
  await expect(review).toContainText("Check the last date");
  await until.fill("2099-03-10");
  await expect(review).toContainText("Through Mar 10, 2099");
  await page.getByLabel("Just once").check();
  await expect(review).toContainText("Just once");
  await expect(review).not.toContainText("Through");
  await page.getByRole("button", { name: "Schedule it" }).click();
  await expect(page.getByText("The clocks change on a night this meets")).toBeVisible();
  await gate(page, "event form daylight saving");

  await page.goto("/groups");
  await page.getByRole("link", { name: "Tuesday Bible Study" }).click();
  await page.getByRole("link", { name: "Schedule an event" }).click();
  await page.getByLabel("Title").fill("Tuesday study night");
  await page.getByLabel("Description").fill("We read a chapter a week.\nCoffee at 6:45.");
  await page.getByLabel("Date", { exact: true }).fill(day(2));
  await page.getByLabel("Starts at").fill("19:00");
  await page.getByLabel("Hours").fill("1");
  await page.getByLabel("Minutes").fill("30");
  await page.getByLabel("Every week").check();
  await expect(page.getByLabel("Last date (optional)")).toBeVisible();
  await expect(page.getByText("Which week of the month")).toBeHidden();
  await page.getByLabel("Where").fill("1200 Elm St, Boise - Room 4, by the library");
  await page.locator("summary", { hasText: "More options" }).click();
  await page.getByLabel("Church only").check();
  await page.getByLabel("Seats (optional)").fill("10001");
  await expect(review).toContainText("Check the seat limit");
  await page.getByLabel("Seats (optional)").fill("12");
  await page.getByLabel("Reminder email").selectOption({ label: "2 hours before" });
  await page.locator("summary", { hasText: "More options" }).click();
  await expect(review).toContainText("Anyone signed in at the church can see it.");
  await expect(review).toContainText("Every week");
  await expect(review).toContainText("7:00 PM (Boise time)");
  await expect(review).toContainText("No end date");
  await expect(review).toContainText("12 per date, then a waitlist");
  await expect(review).toContainText("2 hours before");
  await gate(page, "check schedule");
  await page.getByRole("button", { name: "Schedule it" }).click();
  await expect(page.getByText("Your event is scheduled.")).toBeVisible();
  await expect(page.getByText("Every Tuesday, 7:00 to 8:30 pm")).toBeVisible();
  await expect(page.getByRole("link", { name: "Open in maps" })).toHaveAttribute("href", /^https:\/\/www\.google\.com\/maps\/search\/.*query=1200\+Elm\+St%2C\+Boise$/);
  await expect(page.getByRole("navigation", { name: "Event tools" }).getByRole("link", { name: "Write to the people signed up" })).toBeVisible();
  await gate(page, "event page");
  await page.locator("summary", { hasText: "More" }).click();
  await gate(page, "event page more");

  await page.getByRole("link", { name: "Tuesday Bible Study" }).click();
  await expect(page.getByRole("link", { name: "Tuesday study night" }).first()).toBeVisible();
  await gate(page, "group coming up");
  await page.getByRole("link", { name: "Tuesday study night" }).first().click();
  await expect(page.getByText("7:00 to 8:30 pm")).toBeVisible();
  await expect(page.getByText("We read a chapter a week.", { exact: false })).toBeVisible();
  await expect(page.getByRole("combobox", { name: "Answer for" })).toHaveValue("date");
  await gate(page, "date page");

  await page.getByRole("link", { name: "Event details and other dates" }).click();
  await page.locator("summary", { hasText: "More" }).click();
  await page.getByRole("link", { name: "Edit the event" }).click();
  await expect(page.getByText("Times are in Boise time (America/Boise).")).toBeVisible();
  await gate(page, "event edit");
  await page.getByLabel("Starts at").fill("19:30");
  await page.getByRole("button", { name: "Save" }).click();
  await expect(page.getByText("Saved.")).toBeVisible();
  await expect(page.getByText("Every Tuesday, 7:30 to 9:00 pm")).toBeVisible();

  await page.locator("summary", { hasText: "More" }).click();
  await page.getByRole("link", { name: "Edit the event" }).click();
  await page.getByLabel("Date", { exact: true }).fill(day(3));
  await page.getByRole("button", { name: "Save" }).click();
  await expect(page.getByRole("heading", { name: /^Cancel \d+ dates\?$/ })).toBeVisible();
  await gate(page, "event drop dates");
  await page.getByRole("button", { name: /^Save and cancel/ }).click();
  await expect(page.getByText("Saved.")).toBeVisible();
  await expect(page.getByText("Every Wednesday, 7:30 to 9:00 pm")).toBeVisible();
  await page.getByRole("link", { name: "See all dates" }).click();
  await gate(page, "event all dates");

  await page.goto(page.url().replace("?all=1", ""));
  await page.locator("summary", { hasText: "More" }).click();
  await page.getByRole("button", { name: "Delete the event" }).click();
  await gate(page, "event delete dialog");
  await page.getByRole("dialog").getByRole("button", { name: "Delete" }).click();
  await expect(page.getByText("The event is deleted.")).toBeVisible();
});

test("a second editor can reconcile a draft without losing a new location", async ({ adminPage: page }) => {
  await openHouse(page);
  await page.getByRole("link", { name: /^Sat, / }).first().click();
  await page.locator("summary", { hasText: "More" }).click();
  await page.getByRole("link", { name: "Edit this date" }).click();
  const other = await page.context().newPage();
  await other.goto(page.url());
  await page.getByLabel("Note for this date").fill("Bring a book");
  await other.getByLabel("Place", { exact: true }).fill("Chapel");
  await other.getByRole("button", { name: "Save changes for this date" }).click();
  await expect(other.getByText("Saved.")).toBeVisible();
  await other.close();

  await page.getByRole("button", { name: "Save changes for this date" }).click();
  await expect(page.getByRole("region", { name: "Your unsaved draft" })).toContainText("Bring a book");
  await expect(page.getByLabel("Place", { exact: true })).toHaveValue("Chapel");
  await gate(page, "date conflict");
  await page.getByLabel("Note for this date").fill("Bring a book");
  await page.getByRole("button", { name: "Save changes for this date" }).click();
  await expect(page.getByText("Saved.")).toBeVisible();
  await expect(page.getByText("Chapel", { exact: true })).toBeVisible();
  await expect(page.getByText("Bring a book")).toBeVisible();

  await page.locator("summary", { hasText: "More" }).click();
  await page.getByRole("link", { name: "Edit this date" }).click();
  await page.getByRole("button", { name: "Reset to the event's usual details" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Reset this date" }).click();
  await expect(page.getByText("Back to the event's usual time and place.")).toBeVisible();
  await expect(page.getByText("Bring a book")).toHaveCount(0);
});
