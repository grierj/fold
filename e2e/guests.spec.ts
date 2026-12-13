import { test } from "./fixtures";
import { openHouse } from "./events";
import { expect } from "@playwright/test";
import { gate, watchCSP } from "./gates";

import { latestLink } from "./session";

test.use({ site: "admin" });

test("a guest verifies and cancels an RSVP", async ({ adminPage: page, browser }) => {
  await openHouse(page);
  await page.getByRole("link", { name: /^Sat, / }).first().click();
  const date = page.url().split("?")[0];

  const asker = await (await browser.newContext()).newPage();
  await watchCSP(asker);
  await asker.goto(date);
  await expect(asker.getByRole("heading", { name: "Are you going?" })).toBeVisible();
  await asker.getByRole("link", { name: "RSVP as a guest" }).click();
  await expect(asker.getByRole("heading", { name: "RSVP to Open house" })).toBeVisible();
  await gate(asker, "guest form");
  await asker.getByRole("button", { name: "Email me a link to confirm" }).click();
  await expect(asker.getByText("Check these, then try again")).toBeVisible();
  await gate(asker, "guest form errors");
  await asker.getByLabel("Your name").fill("Vera Visitor");
  await asker.getByLabel("Your email").fill("vera@example.org");
  await asker.getByLabel("I am 18 or older").check();
  await asker.getByRole("button", { name: "Email me a link to confirm" }).click();
  await expect(asker.getByRole("heading", { name: "Check your email" })).toBeVisible();
  await gate(asker, "guest check your email");

  const confirm = await latestLink(page, "vera@example.org", "l");
  const elsewhere = await (await browser.newContext()).newPage();
  await watchCSP(elsewhere);
  await elsewhere.goto(confirm);
  await expect(elsewhere.getByRole("heading", { name: "Confirm your RSVP" })).toBeVisible();
  await gate(elsewhere, "guest confirm");
  await elsewhere.getByRole("button", { name: "Confirm my RSVP" }).click();
  await expect(elsewhere.getByText("You're going. We've emailed you a link")).toBeVisible();
  await expect(elsewhere.getByRole("button", { name: "Cancel my RSVP" })).toBeVisible();
  await expect(elsewhere.getByRole("heading", { name: "Your RSVP", exact: true })).toBeVisible();
  await gate(elsewhere, "date as a guest");
  await elsewhere.goto("/");
  await expect(elsewhere.getByRole("heading", { name: "Your RSVPs" })).toBeVisible();
  await gate(elsewhere, "guest home");
  await elsewhere.setViewportSize({ width: 390, height: 844 });
  const signOut = elsewhere.getByRole("button", { name: "Sign out" });
  const brand = await elsewhere.getByRole("banner").getByRole("link", { name: "Cloverdale Church of God" }).boundingBox();
  expect((await signOut.boundingBox())!.y).toBeLessThan(brand!.y + brand!.height);
  await signOut.click();
  await expect(elsewhere.getByRole("heading", { name: "Sign in", exact: true })).toBeVisible();
  await elsewhere.goto("/");
  await expect(elsewhere.getByRole("heading", { name: /^Welcome to / })).toBeVisible();
  await expect(elsewhere.getByRole("heading", { name: "Your RSVPs" })).toHaveCount(0);

  // The manage link shows the date and a Cancel, and dies once used; then
  // it points back to the date, where Vera may RSVP again.
  const manage = await latestLink(page, "vera@example.org", "g");
  await asker.goto(manage);
  await expect(asker.getByText("You're going.")).toBeVisible();
  await gate(asker, "guest manage");
  await asker.getByRole("button", { name: "Cancel my RSVP" }).click();
  await expect(asker.getByRole("heading", { name: "Your RSVP is cancelled" })).toBeVisible();
  await gate(asker, "guest cancelled");
  await asker.goto(manage);
  await expect(asker.getByRole("heading", { name: "This link no longer works" })).toBeVisible();
  await expect(asker.getByRole("link", { name: "Go to the date" })).toBeVisible();
  await gate(asker, "guest manage link gone");
});

test("a guest can claim a late opening from their original RSVP link", async ({ adminPage: page, browser }) => {
  const start = new Date(Date.now() + 60 * 60 * 1000);
  const timeZone = "America/Boise";
  await page.goto("/admin/events");
  await page.getByRole("link", { name: "Schedule a church-wide event" }).first().click();
  await page.getByLabel("Title").fill("Supper");
  await page.getByLabel("Date", { exact: true }).fill(start.toLocaleDateString("en-CA", { timeZone }));
  await page.getByLabel("Starts at").fill(start.toLocaleTimeString("en-GB", { timeZone, hour: "2-digit", minute: "2-digit" }));
  await page.locator("summary", { hasText: "More options" }).click();
  await page.getByLabel("Public").check();
  await page.getByLabel("Seats (optional)").fill("1");
  await page.getByRole("button", { name: "Schedule it" }).click();
  await page.locator('a[href^="/dates/"]').first().click();
  await page.getByRole("button", { name: "Going", exact: true }).click();
  await expect(page.getByText("You're going. See you there!")).toBeVisible();

  const guest = await (await browser.newContext()).newPage();
  await watchCSP(guest);
  const date = page.url();
  await guest.goto(date);
  await guest.getByRole("link", { name: "RSVP as a guest" }).click();
  await guest.getByLabel("Your name").fill("Vera Visitor");
  await guest.getByLabel("Your email").fill("vera@example.org");
  await guest.getByLabel("I am 18 or older").check();
  await guest.getByRole("button", { name: "Email me a link to confirm" }).click();
  await guest.goto(await latestLink(page, "vera@example.org"));
  await expect(guest.getByText(/first to claim/)).toBeVisible();
  const manage = await latestLink(page, "vera@example.org", "g");
  await page.goto(date);
  await page.getByRole("button", { name: "Can't go", exact: true }).click();
  await expect(guest.getByRole("button", { name: "Claim a seat" })).toBeVisible();
  await guest.goto(manage);
  await gate(guest, "guest claim a seat");
  const claim = guest.getByRole("button", { name: "Claim a seat" });
  await page.getByRole("button", { name: "Going", exact: true }).click();
  await expect(page.getByText("You're going. See you there!")).toBeVisible();
  await claim.click();
  await expect(guest.getByText(/All seats are taken/)).toBeVisible();
  await page.getByRole("button", { name: "Can't go", exact: true }).click();
  await expect(page.getByText(/Got it. Only the people/)).toBeVisible();
  expect((await guest.reload())?.request().method()).toBe("GET");
  await claim.click();
  await expect(guest.getByText("You're going.")).toBeVisible();
  await expect(guest.getByRole("button", { name: "Claim a seat" })).toHaveCount(0);
});
