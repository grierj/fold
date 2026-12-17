import { day } from "./events";
import { test } from "./fixtures";
import { expect } from "@playwright/test";
import { expectNoOverlap, gate } from "./gates";

test.use({ site: "import" });

test("set up rooms once, then reuse features and adjust minimum times", async ({ adminPage: page }) => {
  await page.goto("/admin/events");
  await page.getByRole("link", { name: "Rooms", exact: true }).click();
  await gate(page, "rooms empty");
  await page.getByRole("link", { name: "Import rooms" }).click();
  await gate(page, "rooms upload");
  const file = "Name,Capacity,Features,Hidden,Approval,Setup minutes,Teardown minutes\nHall,,Stage; Kitchen,no,yes,15,10";
  await page.getByLabel("Room spreadsheet").setInputFiles({ name: "rooms.csv", mimeType: "text/csv", buffer: Buffer.from(file) });
  await page.getByRole("button", { name: "Check the file" }).click();
  await expect(page.getByLabel("Minimum setup")).toHaveValue("15");
  await gate(page, "rooms preview");
  await page.getByLabel("Maximum occupancy").fill("80");
  await page.getByRole("button", { name: "Import rooms" }).click();
  await expect(page.getByText("Rooms imported.")).toBeVisible();
  await expect(page.getByRole("link", { name: "Import rooms" })).toHaveCount(0);
  await gate(page, "rooms list");
  await page.getByRole("link", { name: "Hall", exact: true }).click();
  await expect(page.getByLabel("Stage", { exact: true })).toBeChecked();
  await page.getByLabel("Minimum teardown").fill("20");
  await gate(page, "rooms edit");
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page.getByText(/15 min setup · 20 min teardown/)).toBeVisible();
  await page.getByRole("link", { name: "Add a room" }).click();
  await expect(page.getByLabel("Minimum setup")).toHaveValue("0");
  await page.getByRole("textbox", { name: "Room name", exact: true }).fill("Chapel");
  await page.getByLabel("Maximum occupancy").fill("30");
  await page.getByLabel("Stage", { exact: true }).check();
  await gate(page, "rooms add");
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page.getByRole("link", { name: "Chapel", exact: true })).toBeVisible();
});

test("book a church room and recover from a setup conflict", async ({ adminPage: page }) => {
  for (const name of ["Chapel", "Hall"]) {
    await page.goto("/admin/rooms/new");
    await page.getByRole("textbox", { name: "Room name", exact: true }).fill(name);
    await page.getByLabel("Maximum occupancy").fill("40");
    await page.getByLabel("Minimum setup").fill("15");
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await expect(page.getByRole("link", { name, exact: true })).toBeVisible();
  }
  const schedule = async (title: string, at: string) => {
    await page.goto("/events/new");
    await page.getByLabel("Title").fill(title);
    await page.getByLabel("Date", { exact: true }).fill(day(2));
    await page.getByLabel("Starts at").fill(at);
    await page.getByRole("combobox", { name: "Location", exact: true }).selectOption({ index: 4 });
    await expect(page.getByLabel("Where (off-site)")).toBeHidden();
    await page.getByLabel("Extra teardown").fill("15");
    await expect(page.getByText("Room capacity, then a waitlist")).toBeVisible();
    await page.getByRole("button", { name: "Schedule it" }).click();
  };
  await schedule("Lunch", "12:00");
  await expect(page.getByText("Your event is scheduled.")).toBeVisible();
  await expect(page.getByText("Hall", { exact: true }).first()).toBeVisible();
  await schedule("Rehearsal", "13:15");
  await expect(page.getByLabel("Title")).toHaveValue("Rehearsal");
  await expect(page.getByText(/Available at this time.*Chapel/)).toBeVisible();
  await gate(page, "room conflict");
  await page.getByRole("combobox", { name: "Location", exact: true }).selectOption({ index: 3 });
  await page.locator("summary", { hasText: "More options" }).click();
  await page.getByLabel("Seats (optional)").fill("25");
  await page.getByRole("button", { name: "Schedule it" }).click();
  await expect(page.getByText("Your event is scheduled.")).toBeVisible();
  await expect(page.getByText("Chapel", { exact: true }).first()).toBeVisible();

  await page.goto("/admin/rooms");
  await page.getByRole("link", { name: "Chapel", exact: true }).click();
  await page.getByLabel("Maximum occupancy").fill("20");
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page.getByRole("link", { name: /Rehearsal/ })).toBeVisible();
  await expect(page.getByText(/RSVP limit of 25/)).toBeVisible();
  await gate(page, "room capacity conflict");
  await page.getByLabel("Maximum occupancy").fill("25");
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page.getByText(/Capacity 25/)).toBeVisible();
});

test("check availability and review a closure before releasing a booking", async ({ adminPage: page }) => {
  await page.goto("/admin/rooms/new");
  await page.getByRole("textbox", { name: "Room name", exact: true }).fill("Fellowship hall");
  await page.getByLabel("Maximum occupancy").fill("50");
  await page.getByLabel("Minimum setup").fill("15");
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page.getByRole("link", { name: "Fellowship hall", exact: true })).toBeVisible();
  await page.goto("/events/new");
  await page.getByLabel("Title").fill("Tuesday lunch");
  await page.getByLabel("Date", { exact: true }).fill(day(3));
  await page.getByLabel("Starts at").fill("12:00");
  await page.getByRole("button", { name: "Suggest rooms" }).click();
  await expect(page.getByText(/Available at this time.*Fellowship hall/)).toBeVisible();
  await page.getByRole("combobox", { name: "Location", exact: true }).selectOption({ index: 3 });
  await page.getByRole("button", { name: "Schedule it" }).click();
  await expect(page.getByText("Your event is scheduled.")).toBeVisible();
  await page.goto("/rooms?date=" + day(3));
  await expect(page.getByText(/11:45 am to 1:00 pm/)).toBeVisible();
  await page.setViewportSize({ width: 390, height: 900 });
  const [dateBox, capBox, fromBox, toBox] = await expectNoOverlap(
    [page.getByLabel("Date", { exact: true }), page.getByLabel("Minimum capacity"), page.getByLabel("From", { exact: true }), page.getByLabel("To", { exact: true })],
    "room availability phone inputs",
  );
  for (const box of [dateBox, fromBox, toBox]) {
    expect(Math.abs(box.width - capBox.width)).toBeLessThanOrEqual(2);
    expect(Math.abs(box.x - capBox.x)).toBeLessThanOrEqual(2);
  }
  await expect(page.getByLabel("Date", { exact: true })).toHaveCSS("appearance", "none");
  await expect(page.getByLabel("From", { exact: true })).toHaveCSS("appearance", "none");
  await gate(page, "room availability");
  await page.goto("/admin/rooms/closures");
  await page.setViewportSize({ width: 390, height: 900 });
  const [firstDayBox, closeFromBox, closeToBox, hoursBox] = await expectNoOverlap(
    [
      page.getByLabel("First day"),
      page.getByLabel("From", { exact: true }),
      page.getByLabel("To", { exact: true }),
      page.getByLabel("Hours before the event"),
    ],
    "room closures phone inputs",
  );
  for (const box of [firstDayBox, closeFromBox, closeToBox]) {
    expect(Math.abs(box.width - hoursBox.width)).toBeLessThanOrEqual(2);
    expect(Math.abs(box.x - hoursBox.x)).toBeLessThanOrEqual(2);
  }
  await page.getByLabel("Fellowship hall").check();
  await page.getByLabel("First day").fill(day(3));
  await page.getByLabel("From", { exact: true }).fill("11:00");
  await page.getByLabel("To", { exact: true }).fill("11:55");
  await page.getByRole("button", { name: "Preview affected dates" }).click();
  await expect(page.getByText(/Tuesday lunch · Fellowship hall/)).toBeVisible();
  await gate(page, "room closure");
  await page.getByRole("button", { name: "Confirm changes" }).click();
  await expect(page.getByText("Saved.", { exact: true })).toBeVisible();
  await page.goto("/admin/rooms/requests");
  await expect(page.getByRole("link", { name: /Tuesday lunch/ })).toBeVisible();
  await gate(page, "room queue");
});

test("choose a replacement before reactivating a group inside the deadline", async ({ adminPage: page }) => {
  const group = "/groups/abcdefghijklmnopqrstuvwxyz";
  const date = day(3);
  for (const name of ["Chapel", "Hall"]) {
    await page.goto("/admin/rooms/new");
    await page.getByRole("textbox", { name: "Room name", exact: true }).fill(name);
    await page.getByLabel("Maximum occupancy").fill("30");
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await expect(page.getByRole("link", { name, exact: true })).toBeVisible();
  }
  await page.goto(group + "/events/new");
  await page.getByLabel("Title").fill("Wednesday lunch");
  await page.getByLabel("Date", { exact: true }).fill(date);
  await page.getByLabel("Starts at").fill("12:00");
  await page.getByRole("combobox", { name: "Location", exact: true }).selectOption({ index: 4 });
  await page.getByRole("button", { name: "Schedule it" }).click();
  await expect(page.getByText("Your event is scheduled.")).toBeVisible();
  const event = page.url();
  await page.goto(group);
  await page.setViewportSize({ width: 390, height: 900 });
  const groupTools = page.getByRole("navigation", { name: "Group tools" });
  const [schedBox, writeBox, availBox] = await expectNoOverlap(
    [
      groupTools.getByRole("link", { name: "Schedule an event" }),
      groupTools.getByRole("link", { name: "Write to the group" }),
      groupTools.getByRole("link", { name: "Room availability" }),
    ],
    "group tools on phone",
  );
  expect(Math.abs(availBox.width - schedBox.width)).toBeLessThanOrEqual(2);
  expect(availBox.y).toBeGreaterThan(writeBox.y);
  await page.locator("summary", { hasText: /^More$/ }).click();
  await page.getByRole("button", { name: "Archive the group" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Archive the group" }).click();
  await expect(page.getByText(/The group is archived/)).toBeVisible();

  await page.goto("/admin/rooms/closures");
  await page.getByLabel("Hours before the event").fill("360");
  await page.getByRole("button", { name: "Save deadline" }).click();
  await page.getByLabel("Hall", { exact: true }).check();
  await page.getByLabel("First day").fill(date);
  await page.getByLabel("From", { exact: true }).fill("11:00");
  await page.getByLabel("To", { exact: true }).fill("14:00");
  await page.getByRole("button", { name: "Preview affected dates" }).click();
  await expect(page.getByText("No bookings or holds are affected.")).toBeVisible();
  await page.getByRole("button", { name: "Confirm changes" }).click();
  await expect(page.getByText("Saved.", { exact: true })).toBeVisible();

  await page.goto(group);
  await page.locator("summary", { hasText: /^More$/ }).click();
  await page.getByRole("button", { name: "Make it active again" }).click();
  await expect(page.getByText(/Choose a replacement room or cancel/)).toBeVisible();
  const action = page.getByLabel("Choose a room or cancel this date");
  await expect(action.locator("option")).toHaveText(["Choose an action", /Chapel/, /Cancel this date/]);
  await gate(page, "room reactivation");
  await action.selectOption({ index: 1 });
  await page.getByRole("button", { name: "Make it active again" }).click();
  await expect(page.getByText("The group is active again.")).toBeVisible();
  await page.goto(event);
  await expect(page.getByText(/Chapel/).first()).toBeVisible();
  await expect(page.getByRole("navigation", { name: "Event tools" }).getByRole("link", { name: "Room availability" })).toBeVisible();
});
