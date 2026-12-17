import { expect, type Page } from "@playwright/test";
import { test } from "./fixtures";
import { openHouse } from "./events";
import { expectNoOverlap, gate, watchCSP } from "./gates";
import { latestLink, signIn } from "./session";

test.use({ site: "members" });

function item(page: Page, name: string) {
  return page.locator("#signup article").filter({ has: page.getByRole("heading", { name, exact: true }) });
}

test("organize a potluck, change a dish and manage a guest sign-up", async ({ adminPage: leader, browser }) => {
  await openHouse(leader);
  await leader.getByRole("link", { name: /^Sat, / }).first().click();
  await leader.setViewportSize({ width: 1280, height: 900 });
  const dateTools = leader.getByRole("region", { name: "Date tools" });
  const [editBtn, signupBtn, openBtn, writeBtn, cancelBtn] = await expectNoOverlap(
    [
      dateTools.getByRole("link", { name: "Edit this date" }),
      dateTools.getByRole("link", { name: "Add sign-up list" }),
      dateTools.getByRole("link", { name: "Who can see this date" }),
      dateTools.getByRole("link", { name: "Write to the people signed up" }),
      dateTools.getByRole("button", { name: "Cancel this date" }),
    ],
    "date tools desktop rows",
  );
  expect(Math.abs(editBtn.y - signupBtn.y)).toBeLessThanOrEqual(4);
  expect(Math.abs(editBtn.y - openBtn.y)).toBeLessThanOrEqual(4);
  expect(writeBtn.y).toBeGreaterThan(editBtn.y + editBtn.height - 1);
  expect(Math.abs(writeBtn.y - cancelBtn.y)).toBeLessThanOrEqual(4);
  expect(cancelBtn.x).toBeGreaterThan(writeBtn.x + writeBtn.width);
  await leader.getByRole("link", { name: "Add sign-up list" }).click();
  const date = leader.url().split("/signup")[0];
  await leader.getByRole("button", { name: "Start with a potluck list" }).click();
  await expect(leader.getByLabel("Heading", { exact: true })).toHaveValue("Potluck sign-up");
  await leader.getByLabel("Heading", { exact: true }).fill("Lunch together");
  await leader.getByLabel("Introductory note").fill("Bring a serving spoon if you have one.");
  await leader.getByRole("button", { name: "Save heading" }).click();
  await expect(leader.getByText("Saved.", { exact: true })).toBeVisible();
  const extra = leader.getByRole("region", { name: "Add an item" });
  await extra.getByLabel("Title").fill("Bread");
  await extra.getByLabel("How many needed").fill("3");
  await extra.getByRole("button", { name: "Add item" }).click();
  await expect(leader.getByText("Item added.")).toBeVisible();
  await leader.getByLabel("Find someone by name").fill("Sam");
  await leader.getByRole("button", { name: "Find", exact: true }).click();
  await leader.locator("summary", { hasText: "Sam Member" }).click();
  const linked = leader.locator("#add details[open]");
  await linked.getByLabel("Item").selectOption({ label: "Bread · 3 of 3 left" });
  await linked.getByLabel("What are they bringing?").fill("Sourdough");
  await gate(leader, "potluck organizer");
  await linked.getByRole("button", { name: "Add" }).click();
  await expect(leader.getByText("Sam Member · Sourdough")).toBeVisible();
  const offline = leader.locator("#add form").filter({ has: leader.getByRole("button", { name: "Add entry" }) });
  await offline.getByLabel("Name").fill("Jo Baker");
  await offline.getByLabel("Item").selectOption({ label: "Bread · 2 of 3 left" });
  await offline.getByLabel("What are they bringing?").fill("Rolls");
  await offline.getByRole("button", { name: "Add entry" }).click();
  await expect(leader.getByText("Jo Baker · Rolls")).toBeVisible();

  const member = await (await browser.newContext()).newPage();
  await watchCSP(member);
  await signIn(member, "noor@example.org");
  await member.goto(date);
  await expect(member.getByRole("heading", { name: "Lunch together" })).toBeVisible();
  await expect(member.getByText("Bring a serving spoon if you have one.")).toBeVisible();
  const dessert = item(member, "Dessert");
  await dessert.locator("summary", { hasText: "Sign up" }).click();
  await expect(dessert.getByLabel("Also mark me as Going")).toBeChecked();
  await dessert.getByLabel("What are you bringing?").fill("Apple pie");
  await gate(member, "member signing up");
  await dessert.getByRole("button", { name: "Sign up" }).click();
  await expect(member.getByRole("button", { name: "Going", exact: true })).toHaveAttribute("aria-pressed", "true");
  await expect(dessert).toContainText("Apple pie");
  await dessert.locator("summary", { hasText: "Edit" }).click();
  const edit = dessert.locator("details[open]");
  await member.setViewportSize({ width: 390, height: 900 });
  await expectNoOverlap(
    [dessert.locator("li > span").first(), dessert.getByRole("button", { name: /Remove your entry/ }), edit.locator("form")],
    "expanded signup entry edit on phone",
  );
  await edit.getByLabel("What are you bringing?").fill("Peach pie");
  await edit.getByRole("button", { name: "Save changes" }).click();
  await expect(dessert).toContainText("Peach pie");
  await member.getByRole("button", { name: "Can't go", exact: true }).click();
  await expect(member.getByText(/still signed up to bring items/)).toBeVisible();
  await expect(dessert).toContainText("Peach pie");
  await gate(member, "dish after declining");
  await dessert.getByRole("button", { name: /Remove your entry/ }).click();
  await member.getByRole("dialog").getByRole("button", { name: "Remove" }).click();
  await expect(member.getByText("Removed from the sign-up list.")).toBeVisible();
  await expect(dessert).not.toContainText("Peach pie");

  const guest = await (await browser.newContext()).newPage();
  await watchCSP(guest);
  await guest.goto(date);
  const bread = item(guest, "Bread");
  await expect(bread).toContainText("1 of 3 left");
  await expect(bread).toContainText("Sourdough");
  await expect(bread).toContainText("Rolls");
  await expect(guest.locator("#signup")).not.toContainText(/Sam Member|Jo Baker|Noor Import|@example.org/);
  await gate(guest, "public potluck");
  await bread.getByRole("link", { name: "Sign up as a guest" }).click();
  await expect(guest.getByRole("heading", { name: "Bread" })).toBeVisible();
  await expect(guest.getByLabel("Also mark me as Going")).toBeChecked();
  await guest.getByLabel("Your name").fill("Vera Visitor");
  await guest.getByLabel("Your email").fill("vera@example.org");
  await guest.getByLabel("I am 18 or older").check();
  await guest.getByLabel("What are you bringing?").fill("Cornbread");
  await gate(guest, "guest sign-up form");
  await guest.getByRole("button", { name: "Email me a link to confirm" }).click();
  await expect(guest.getByRole("heading", { name: "Check your email" })).toBeVisible();
  await guest.goto(await latestLink(leader, "vera@example.org"));
  await expect(guest.getByText("Signed up, and you're going.")).toBeVisible();
  await expect(bread).toContainText("You · Cornbread");
  await guest.goto(await latestLink(leader, "vera@example.org", "g"));
  await expect(guest.getByText("Bread · Cornbread")).toBeVisible();
  await gate(guest, "guest managing a dish");
  await guest.getByRole("button", { name: "Remove", exact: true }).click();
  await expect(guest.getByText("Bread · Cornbread")).toHaveCount(0);
  await expect(guest.getByRole("button", { name: "Cancel my RSVP" })).toBeVisible();
  await guest.getByRole("link", { name: "See the date" }).click();
  await expect(bread).toContainText("1 of 3 left");
});
