import { expect, type Browser, type Page } from "@playwright/test";
import { gate, watchCSP } from "./gates";

// Slice 3, milestone 1: email choices and unsubscribe, through the gates.
// Runs in slice 2's session, after its last milestone, as Pat, an admin:
// a new sign-in for Pat would pass the sign-in form's hourly limit.

const admin = "pat@cloverdale.example";

export async function slice3m1(page: Page, browser: Browser) {

  // The church's foot for optional email (DEC-116, DEC-130).
  await page.goto("/admin/requests");
  await page.getByRole("navigation", { name: "Admin" }).getByRole("link", { name: "Settings" }).click();
  await expect(page.getByRole("heading", { name: "Settings", level: 1 })).toBeVisible();
  await expect(page.getByText("Add your mailing address")).toBeVisible();
  await gate(page, "admin email settings");
  await page.getByLabel("Where replies go").fill("not an address");
  await page.getByRole("region", { name: "Email" }).getByRole("button", { name: "Save" }).click();
  await expect(page.getByText("Check these, then try again")).toBeVisible();
  await gate(page, "admin email settings errors");
  await page.getByLabel("Church mailing address").fill("1234 W Main St, Boise, ID 83702");
  await page.getByLabel("Where replies go").fill("office@cloverdale.example");
  await page.getByRole("region", { name: "Email" }).getByRole("button", { name: "Save" }).click();
  await expect(page.getByText("Saved.")).toBeVisible();
  await gate(page, "admin email settings saved");

  // A person's own switches, reached from the profile (DEC-115, DEC-98).
  await page.goto("/profile");
  await page.getByRole("link", { name: "Email settings" }).click();
  await expect(page.getByRole("heading", { name: "Email settings" })).toBeVisible();
  await gate(page, "email settings");
  const group = page.getByRole("button", { name: "Group updates" });
  await expect(group).toHaveAttribute("aria-pressed", "true");
  await group.focus();
  await page.keyboard.press("Enter");
  await expect(page.getByText("Saved.")).toBeVisible();
  await expect(group).toHaveAttribute("aria-pressed", "false");
  await expect(group).toBeFocused();
  await gate(page, "email settings saved");
  await page.getByRole("button", { name: "Turn off all optional email" }).click();
  await expect(page.getByText("All optional email is off")).toBeVisible();
  await expect(page.getByRole("button", { name: "Event updates" })).toBeDisabled();
  await gate(page, "email settings all off");
  await page.getByRole("button", { name: "Turn off all optional email" }).click();
  await expect(page.getByRole("button", { name: "Event updates" })).toBeEnabled();
  await page.reload();
  await expect(page.getByRole("button", { name: "Group updates" })).toHaveAttribute("aria-pressed", "false");

  // An account request tells Pat under admin notices; that email's
  // unsubscribe link, opened signed out (DEC-114).
  const asker = await (await browser.newContext()).newPage();
  await asker.goto("/request");
  await asker.getByLabel("Your name").fill("Una Asker");
  await asker.getByLabel("Your email").fill("una@example.org");
  await asker.getByLabel("I am 18 or older").check();
  await asker.getByRole("button", { name: "Ask for an account" }).click();
  const notice = page.locator("li", { hasText: `To ${admin}` }).filter({ hasText: "Una Asker asked for an account." });
  await expect.poll(async () => {
    await page.goto("/dev/outbox");
    return notice.count();
  }, { timeout: 10_000 }).toBeGreaterThan(0);
  const text = await notice.first().locator("[data-outbox-text]").innerText();
  expect(text).toContain("Email settings: ");
  expect(text).toContain("1234 W Main St, Boise, ID 83702");
  const link = text.match(/http:\/\/[^\s]+\/u\/[A-Za-z0-9_-]{43}/)![0];
  const stranger = await (await browser.newContext()).newPage();
  await watchCSP(stranger);
  await stranger.goto(link);
  await expect(stranger.getByRole("heading", { name: /^Turn off .+\?$/ })).toBeVisible();
  await gate(stranger, "unsubscribe page");
  await stranger.getByRole("button", { name: /^Turn off / }).click();
  await expect(stranger.getByRole("heading", { name: "You're unsubscribed" })).toBeVisible();
  await gate(stranger, "unsubscribed");
  await stranger.goto(link.replace(/[A-Za-z0-9_-]{43}$/, "A".repeat(43)));
  await expect(stranger.getByRole("heading", { name: "This link no longer works" })).toBeVisible();
  await gate(stranger, "unsubscribe link dead");
}
