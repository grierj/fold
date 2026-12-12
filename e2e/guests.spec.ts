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
  await gate(elsewhere, "date as a guest");
  await elsewhere.goto("/");
  await expect(elsewhere.getByRole("heading", { name: "Your RSVPs" })).toBeVisible();
  await gate(elsewhere, "guest home");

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
