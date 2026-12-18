import { expect } from "@playwright/test";
import { test } from "./fixtures";
import { day } from "./events";
import { gate, watchCSP } from "./gates";
import { latestLink, signIn } from "./session";

test.use({ site: "members" });

test("track an in-person fee and show each attendee only their own status", async ({ adminPage: leader, browser }) => {
  await leader.goto("/admin/events");
  await leader.getByRole("link", { name: "Schedule a church-wide event" }).first().click();
  await leader.getByLabel("Title").fill("Workbook class");
  await leader.getByLabel("Date", { exact: true }).fill(day(6));
  await leader.getByLabel("Starts at").fill("10:00");
  await leader.locator("summary", { hasText: "More options" }).click();
  await leader.getByLabel("Public").check();
  await leader.getByLabel("Fee amount").fill("25.00");
  await leader.getByLabel("Fee note").fill("Includes workbook");
  await expect(leader.locator("#schedule-review")).toContainText("$25 — Includes workbook");
  await leader.getByRole("button", { name: "Schedule it" }).click();
  await expect(leader.getByText("Your event is scheduled.")).toBeVisible();
  const event = leader.url().split("?")[0];
  await leader.getByRole("link", { name: /^Sat, / }).first().click();
  const date = leader.url();

  const member = await (await browser.newContext()).newPage();
  await watchCSP(member);
  await signIn(member, "sam@example.org");
  await member.goto(date);
  await expect(member.getByText("Fee: $25 — Includes workbook")).toBeVisible();
  await member.getByRole("button", { name: "Going", exact: true }).click();
  await expect(member.getByText(/Includes workbook — Unpaid/)).toBeVisible();

  const guest = await (await browser.newContext()).newPage();
  await watchCSP(guest);
  await guest.goto(date);
  await guest.getByRole("link", { name: "RSVP as a guest" }).click();
  await guest.getByLabel("Your name").fill("Vera Visitor");
  await guest.getByLabel("Your email").fill("vera@example.org");
  await guest.getByLabel("I am 18 or older").check();
  await guest.getByRole("button", { name: "Email me a link to confirm" }).click();
  await expect(guest.getByRole("heading", { name: "Check your email" })).toBeVisible();
  await guest.goto(await latestLink(leader, "vera@example.org"));
  await expect(guest.getByText(/Includes workbook — Unpaid/)).toBeVisible();
  const manage = await latestLink(leader, "vera@example.org", "g");

  await leader.goto(date);
  await leader.getByRole("link", { name: "Track fees" }).click();
  await expect(leader.getByText("$0 collected of $50 expected")).toBeVisible();
  const sam = leader.getByRole("listitem").filter({ hasText: "Sam Member" });
  const vera = leader.getByRole("listitem").filter({ hasText: "Vera Visitor" });
  await sam.locator("summary").click();
  await sam.getByLabel("Leader note").fill("paid $10 of $25");
  await gate(leader, "fee tracker with partial payment");
  await sam.getByRole("button", { name: "Save" }).click();
  await expect(sam.getByText("paid $10 of $25")).toBeVisible();
  await vera.getByRole("button", { name: "Mark paid" }).click();
  await expect(leader.getByText("$25 collected of $50 expected")).toBeVisible();
  await sam.locator("summary").click();
  await sam.getByLabel("Status").selectOption("waived");
  await sam.getByLabel("Leader note").fill("Scholarship approved");
  await sam.getByRole("button", { name: "Save" }).click();
  await expect(leader.getByText("$25 collected of $25 expected")).toBeVisible();
  await leader.getByLabel("Find someone by name").fill("Noor");
  await leader.getByRole("button", { name: "Find", exact: true }).click();
  await leader.locator("summary", { hasText: "Noor Import" }).click();
  await gate(leader, "fee tracker and name search");

  for (const url of [date, event]) {
    await member.goto(url);
    await expect(member.getByText(/Includes workbook — Waived/)).toBeVisible();
    await expect(member.locator("main")).not.toContainText(/Scholarship approved|Marked paid|Track fees/);
  }
  await gate(member, "member fee");
  for (const url of [date, manage]) {
    await guest.goto(url);
    await expect(guest.getByText(/Includes workbook — Marked paid/)).toBeVisible();
    await expect(guest.locator("main")).not.toContainText(/Scholarship approved|Waived|Track fees/);
  }
  await gate(guest, "guest fee");

  const plain = await browser.newPage({ javaScriptEnabled: false, storageState: await leader.context().storageState() });
  await plain.goto(event);
  await plain.getByRole("link", { name: "Track fees" }).click();
  await plain.getByLabel("Find someone by name").fill("Noor");
  await plain.getByRole("button", { name: "Find", exact: true }).click();
  await plain.locator("summary", { hasText: "Noor Import" }).click();
  const add = plain.locator("details[open]");
  await add.getByLabel("Status").selectOption("unpaid");
  await add.getByLabel("Leader note").fill("paid $10 of $25");
  await add.getByRole("button", { name: "Save" }).click();
  const noor = plain.getByRole("listitem").filter({ hasText: "Noor Import" });
  await expect(noor).toContainText("No RSVP");
  await noor.getByRole("button", { name: "Mark paid" }).click();
  await expect(plain.getByText("$50 collected of $50 expected")).toBeVisible();
  await expect(noor).toContainText("paid $10 of $25");
  await plain.close();
});
