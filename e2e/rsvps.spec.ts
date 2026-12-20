import { day } from "./events";
import { latestLink } from "./session";
import { test } from "./fixtures";
import { expect, type Page } from "@playwright/test";
import { gate, watchCSP } from "./gates";

test.use({ site: "group" });

test("open a date, manage RSVPs and promote the next person waiting", async ({ adminPage: page, browser }) => {
  // A weekly invite-only event, then one date of it.
  await page.goto("/groups");
  await page.getByRole("link", { name: "Tuesday Bible Study" }).click();
  await page.getByRole("link", { name: "Schedule an event" }).click();
  await page.getByLabel("Title").fill("Thursday prayer");
  await page.getByLabel("Date", { exact: true }).fill(day(4));
  await page.getByLabel("Starts at").fill("18:00");
  await page.getByLabel("Every week").check();
  await page.getByLabel("Where").fill("The chapel");
  await page.getByLabel("Video call link (optional)").fill("https://meet.example.org/thursday-prayer");
  await page.locator("summary", { hasText: "More options" }).click();
  await expect(page.getByLabel("Why open it wider than the group? (optional)")).toBeHidden();
  await page.getByLabel("Public").check();
  await expect(page.getByLabel("Why open it wider than the group? (optional)")).toBeVisible();
  await gate(page, "event form opening wider");
  await page.getByLabel("Invite only").check();
  await page.getByRole("button", { name: "Schedule it" }).click();
  await expect(page.getByText("Your event is scheduled.")).toBeVisible();

  await page.getByRole("link", { name: /^Thu, / }).first().click();
  const tools = page.getByRole("region", { name: "Date tools" });
  await expect(tools.getByRole("link", { name: "Edit this date" })).toBeVisible();
  await expect(tools.getByRole("link", { name: "Who can see this date" })).toBeVisible();
  await expect(tools.getByRole("button", { name: "Cancel this date" })).toBeVisible();
  await gate(page, "date tools");
  await page.getByRole("button", { name: "Cancel this date" }).click();
  await gate(page, "date cancel dialog");
  await page.getByRole("dialog").getByRole("button", { name: "Cancel this date" }).click();
  await expect(page.getByText("The people running the event cancelled this date.")).toBeVisible();
  await gate(page, "date cancelled by hand");
  await page.getByRole("button", { name: "Bring this date back" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Bring it back" }).click();
  await expect(page.getByText("This date is back on.")).toBeVisible();

  // Open it to everyone, with a reason; a stranger sees only that date.
  await page.getByRole("link", { name: "Who can see this date" }).click();
  await gate(page, "date open form");
  await page.getByLabel("Public").check();
  await page.getByLabel("Why open it wider than the group? (optional)").fill("Anyone may come to this one.");
  await gate(page, "date open form with reason");
  await page.getByRole("button", { name: "Save" }).click();
  await expect(page.getByText("open wider than the rest of the event")).toBeVisible();
  const opened = page.url().split("?")[0];
  const stranger = await (await browser.newContext()).newPage();
  await watchCSP(stranger);
  await stranger.goto(opened);
  await expect(stranger.getByRole("heading", { name: "Thursday prayer" })).toBeVisible();
  await expect(stranger.getByText("Tuesday Bible Study")).toHaveCount(0);
  await expect(stranger.getByRole("link", { name: "Event details" })).toHaveCount(0);
  await gate(stranger, "opened date to a stranger");

  await page.goto("/admin/events");
  await gate(page, "admin church events empty");
  await page.getByRole("link", { name: "Schedule a church-wide event" }).first().click();
  await gate(page, "church-wide event form");
  await page.getByLabel("Title").fill("Wednesday family supper");
  await page.getByLabel("Date", { exact: true }).fill(day(3));
  await page.getByLabel("Starts at").fill("17:30");
  await page.getByLabel("Every week").check();
  await page.getByRole("button", { name: "Schedule it" }).click();
  await expect(page.getByText("Church-wide")).toBeVisible();
  await gate(page, "church-wide event page");
  await page.locator("summary", { hasText: "More" }).click();
  await page.getByRole("link", { name: "Hosts" }).click();
  await gate(page, "hosts empty");
  await page.getByLabel("Find someone by name").fill("Sam");
  await page.getByRole("button", { name: "Find" }).click();
  await gate(page, "hosts search");
  await page.getByRole("button", { name: "Make a host" }).click();
  await expect(page.getByText("They're now a host, and they've been told.")).toBeVisible();
  await gate(page, "hosts named");
  await page.goto("/admin/events");
  await gate(page, "admin church events");

  await page.goto("/profile");
  await gate(page, "profile time zone");
  await page.getByLabel("Your time zone").selectOption("America/New_York");
  await expect(page.locator("#zone-form").getByRole("status")).toHaveText(/Saved/);
  await page.goto("/admin/events");
  await page.getByRole("link", { name: "Wednesday family supper" }).click();
  await expect(page.getByText("This event keeps Boise time. Times here are shown in New York time.")).toBeVisible();
  await expect(page.getByText(/7:30 to 8:30 pm/).first()).toBeVisible();
  await page.goto("/profile");
  await page.getByLabel("Your time zone").selectOption("America/Boise");
  await expect(page.locator("#zone-form").getByRole("status")).toHaveText(/Saved/);

  await page.goto("/admin/requests");
  await page.getByLabel("Their name").fill("Zed Zone");
  await page.getByLabel("Their email").fill("zed@example.org");
  await page.getByLabel("They are 18 or older").check();
  await page.getByRole("button", { name: "Send the invitation" }).click();
  const zedLink = await latestLink(page, "zed@example.org", "invite");
  const zed = await (await browser.newContext({ timezoneId: "America/Chicago" })).newPage();
  await watchCSP(zed);
  await zed.goto(zedLink);
  await zed.getByLabel("I am 18 or older").check();
  await zed.getByRole("button", { name: "Accept the invitation" }).click();
  await expect(zed.getByRole("heading", { name: /^Good (morning|afternoon|evening), / })).toBeVisible();
  await expect.poll(async () => {
    await zed.goto("/profile");
    return zed.getByLabel("Your time zone").inputValue();
  }, { timeout: 10_000 }).toBe("America/Chicago");
  await answerSeries(page);
  await waitlist(page, zed, opened);
});

async function answerSeries(page: Page) {
  await page.goto("/groups");
  await page.getByRole("link", { name: "Tuesday Bible Study" }).click();
  await page.getByRole("link", { name: "Thursday prayer" }).first().click();
  await expect(page.getByRole("heading", { name: "Are you going?" })).toBeVisible();
  await expect(page.getByText("New dates added later won't be answered for you.")).toBeVisible();
  const replies = page.getByRole("group", { name: "Your answer" });
  const going = replies.getByRole("button", { name: "Going" });
  const neutral = await replies.getByRole("button", { name: "Maybe" }).evaluate(b => getComputedStyle(b).backgroundColor);
  await expect(going).toHaveAttribute("aria-pressed", "false");
  await expect(going).toHaveCSS("background-color", neutral);
  await gate(page, "date answer");

  await going.click();
  await expect(page.getByText("You're going. See you there!")).toBeVisible();
  await expect(going).toHaveAttribute("aria-pressed", "true");
  await expect(going).not.toHaveCSS("background-color", neutral);
  await expect(page.locator("#answer .status-line")).toHaveCSS("transition-duration", "0.16s");
  await page.setViewportSize({ width: 320, height: 740 });
  await page.evaluate(() => { document.documentElement.style.fontSize = "200%"; });
  for (const button of await replies.getByRole("button").all()) {
    expect(await button.evaluate(b => b.scrollWidth <= b.clientWidth)).toBe(true);
  }
  await page.evaluate(() => { document.documentElement.style.fontSize = ""; });
  await expect(page.getByText("1 going")).toBeVisible();
  await expect(page.getByRole("link", { name: "Join the video call" })).toHaveAttribute("href", "https://meet.example.org/thursday-prayer");
  await page.locator("#answer summary", { hasText: "Show who's coming" }).click();
  await gate(page, "date answered");

  const scope = page.getByRole("combobox", { name: "Answer for" });
  await expect(scope).toHaveValue("date");
  await expect(scope).toHaveAccessibleDescription("New dates added later won't be answered for you.");
  await scope.selectOption({ label: "All event dates" });
  // A live headcount refresh between selecting a scope and answering must
  // keep the choice, even when the focus has moved to a button.
  const decline = page.getByRole("button", { name: "Can't go" });
  await decline.focus();
  await page.locator("#answer").evaluate((answer) => new Promise<void>((resolve) => {
    document.addEventListener("htmx:afterSettle", () => resolve(), { once: true });
    answer.dispatchEvent(new CustomEvent("live"));
  }));
  await expect(scope).toHaveValue("all");
  await expect(decline).toBeFocused();
  await decline.click();
  await expect(page.getByText(/Say you can't go to \d+ dates\?/)).toBeVisible();
  await gate(page, "answer can't go confirm");
  await page.getByRole("button", { name: /^Yes, I can't go to/ }).click();
  await expect(page.getByText("Got it. Only the people running the event see this.")).toBeVisible();
  await expect(page.getByText(/1 can't go/)).toBeVisible();
  await expect(scope).toHaveValue("date");

  await page.goto("/groups");
  await page.getByRole("link", { name: "Tuesday Bible Study" }).click();
  await expect(page.getByRole("link", { name: /Thursday prayer.*Can't go/ }).first()).toBeVisible();
  await gate(page, "group with my answers");
  await page.locator("summary", { hasText: "More" }).click();
  await page.getByRole("button", { name: "Leave the group" }).click();
  await gate(page, "group leave dialog");
  await page.getByRole("dialog").getByRole("button", { name: "Stay" }).click();
}

async function waitlist(page: Page, zed: Page, opened: string) {
  await page.goto("/admin/events");
  await page.getByRole("link", { name: "Schedule a church-wide event" }).first().click();
  await page.getByLabel("Title").fill("Membership class");
  await page.getByLabel("Date", { exact: true }).fill(day(5));
  await page.getByLabel("Starts at").fill("18:00");
  await page.locator("summary", { hasText: "More options" }).click();
  await page.getByLabel("Seats (optional)").fill("1");
  await gate(page, "event form with seats");
  await page.getByRole("button", { name: "Schedule it" }).click();
  await expect(page.getByText("Your event is scheduled.")).toBeVisible();
  await page.getByRole("link", { name: /^Fri, / }).first().click();
  const date = page.url().split("?")[0];
  await page.getByRole("button", { name: "Going", exact: true }).click();
  await expect(page.getByText("You're going. See you there!")).toBeVisible();

  await zed.goto(date);
  await expect(zed.getByText("The one seat is taken.")).toBeVisible();
  const join = zed.getByRole("button", { name: "Join the waitlist" });
  await expect(join).toHaveCSS("background-color", await zed.getByRole("button", { name: "Maybe" }).evaluate(b => getComputedStyle(b).backgroundColor));
  await join.click();
  await expect(zed.getByRole("button", { name: "On the waitlist" })).toHaveAttribute("aria-pressed", "true");
  await expect(zed.getByText("You're on the waitlist, number 1.", { exact: true })).toBeVisible();
  await expect(zed.getByText(/We'll email you if you get a seat.*two hours/)).toBeVisible();
  await expect(zed.getByText("1 going · 1 on the waitlist")).toBeVisible();
  await gate(zed, "date full with the waitlist line");

  await page.reload();
  await page.locator("#answer summary", { hasText: "Show who's coming" }).click();
  await expect(page.getByText("On the waitlist, in order")).toBeVisible();
  await gate(page, "date who's coming with remove");
  await page.getByRole("button", { name: "Remove Pat Admin" }).click();
  await expect(page.getByRole("dialog")).toBeVisible();
  await gate(page, "date remove confirmation");
  await page.getByRole("dialog").getByRole("button", { name: "Remove" }).click();
  await expect(page.getByText("Pat Admin is off this date.")).toBeVisible();
  await zed.goto("/notices");
  await expect(zed.getByText(/A seat opened, so you're going to “Membership class”/)).toBeVisible();

  await page.goto(date);
  await page.getByRole("link", { name: "Event details" }).click();
  await page.locator("summary", { hasText: "More" }).click();
  await page.getByRole("button", { name: "Delete the event" }).click();
  await expect(page.getByRole("dialog").getByText("1 other person signed up will be told.")).toBeVisible();
  await gate(page, "event delete confirmation with count");
  await page.getByRole("dialog").getByRole("button", { name: "Delete" }).click();
  await zed.goto("/notices");
  await expect(zed.getByText(/“Membership class” was deleted/)).toBeVisible();

  // Closing the opened date again removes nobody, and lists Zed, who answered it,
  // with Remove beside him.
  await zed.goto(opened);
  await zed.getByRole("button", { name: "Going", exact: true }).click();
  await expect(zed.getByText("You're going. See you there!")).toBeVisible();
  await page.goto(opened);
  await page.getByRole("link", { name: "Who can see this date" }).click();
  await page.getByLabel("The same as the event").check();
  await page.getByRole("button", { name: "Save" }).click();
  await expect(page.getByText("Nobody is removed.")).toBeVisible();
  await expect(page.getByText("Zed Zone", { exact: true })).toBeVisible();
  await gate(page, "date more private list");
  await page.getByRole("button", { name: "Remove Zed Zone" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Remove" }).click();
  await expect(page.getByText("Zed Zone is off this date.")).toBeVisible();
  await page.getByRole("button", { name: "Make it Invite only" }).click();
  await expect(page.getByText("Saved. This date is back to who can see the rest of the event.")).toBeVisible();
  await gate(page, "date closed again");
}
