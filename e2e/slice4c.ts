import { expect, type Browser, type Page } from "@playwright/test";
import { gate, watchCSP } from "./gates";
import { latestLink } from "./session";
import { giveCode } from "./totp";

// Slice 4, milestone 3: the people import, through the gates. Runs in slice
// 2's session after milestone 2, as Pat. The file is saved with semicolons
// and holds a new person, Noor; Una, whose account request from slice 3
// waits and is approved (R93); Vera, slice 2's guest, who becomes a member;
// Sam, who leads the group already; Ivy, who joins it; and rows that cannot
// be used. Noor opens her one welcome, which names her group (R92).

const pat = "pat@cloverdale.example";
const noor = "noor@example.org";

const file = [
  "Name;Email;Groups",
  "Noor Import;noor@example.org;Tuesday Bible Study",
  "Una Asker;una@example.org;Tuesday Bible Study",
  "Vera Visitor;vera@example.org;",
  "Sam Member;sam@example.org;Tuesday Bible Study",
  "Ivy Admin;ivy@example.org;Tuesday Bible Study",
  "Bad Address;not-an-address;",
  "Twin One;twin@example.org;",
  "Twin Two;twin@example.org;",
  "Nobody Here;nobody@example.org;Bowling League",
].join("\r\n");

// importIt presses Import, giving Pat's code again first when it was given
// too long ago, which brings him back to the preview to press it again.
async function importIt(page: Page) {
  await page.getByRole("button", { name: "Import", exact: true }).click();
  const again = page.getByRole("heading", { name: "Enter your code again" });
  await expect(again.or(page.getByRole("heading", { name: /^(Check before you import|Imported)$/ }))).toBeVisible();
  if (await again.isVisible()) {
    await giveCode(page, pat);
    await expect(page.getByRole("heading", { name: "Check before you import" })).toBeVisible();
    await page.getByRole("button", { name: "Import", exact: true }).click();
  }
}

export async function slice4m3(page: Page, browser: Browser) {
  await page.goto("/admin/people");
  await page.getByRole("link", { name: "Import people" }).click();
  await expect(page.getByRole("heading", { name: "Import people" })).toBeVisible();
  await expect(page.getByRole("link", { name: "Download an example spreadsheet" })).toHaveAttribute("download", "people-example.csv");
  await gate(page, "import form");
  await page.getByRole("button", { name: "Check the file" }).click();
  await expect(page.getByText("Choose the spreadsheet to import, saved as a CSV file.")).toBeVisible();
  await gate(page, "import form error");

  await page.getByLabel("Spreadsheet").setInputFiles({ name: "people.csv", mimeType: "text/csv", buffer: Buffer.from(file) });
  await page.getByRole("button", { name: "Check the file" }).click();
  await expect(page.getByRole("heading", { name: "Check before you import" })).toBeVisible();
  for (const line of [
    "1 new person gets an account and a welcome email",
    "1 account request is approved",
    "1 guest becomes a member",
    "1 person who already has an account joins groups",
    "1 person who already has an account is left as they are",
    "4 rows can't be used",
    "Could not be used: the address is in the file twice.",
    "Could not be used: no active group is called “Bowling League”.",
    "Their account request will be approved. Joins Tuesday Bible Study.",
    "Becomes a member, keeping their RSVPs.",
    "Nothing to change.",
  ]) {
    await expect(page.getByText(line).first()).toBeVisible();
  }
  await gate(page, "import preview");

  // The adult tick is required.
  await importIt(page);
  await expect(page.getByText("Confirm everyone here is 18 or older to import them.")).toBeVisible();
  await gate(page, "import preview no tick");
  await page.getByLabel("Everyone here is 18 or older").check();
  await importIt(page);
  await expect(page.getByRole("heading", { name: "Imported" })).toBeVisible();
  await expect(page.getByText("1 new person is getting an account now.")).toBeVisible();
  await expect(page.getByText("1 account request is being approved.")).toBeVisible();
  await expect(page.getByText("1 guest is becoming a member.")).toBeVisible();
  await gate(page, "import done");

  // Noor's welcome opens on a page with a button, then signs her in.
  let link = "";
  await expect.poll(async () => (link = await latestLink(page, noor)), { timeout: 10_000 }).not.toBe("");
  await expect(page.locator("li", { hasText: `To ${noor}` }).first()).toContainText("You're in “Tuesday Bible Study”.");
  const welcome = await (await browser.newContext()).newPage();
  await watchCSP(welcome);
  await welcome.goto(link);
  await expect(welcome.getByRole("heading", { name: "Welcome to Cloverdale Church of God" })).toBeVisible();
  await gate(welcome, "welcome link");
  await welcome.getByRole("button", { name: "Sign in" }).click();
  await expect(welcome.getByRole("heading", { name: /^Good (morning|afternoon|evening), Noor Import$/ })).toBeVisible();
  await welcome.goto("/groups");
  await expect(welcome.getByRole("link", { name: "Tuesday Bible Study" })).toBeVisible();
}
