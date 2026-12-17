import { expect } from "@playwright/test";
import { test } from "./fixtures";
import { gate, watchCSP } from "./gates";
import { latestLink, signIn } from "./session";

test.use({ site: "members" });

test("a leader can follow an email invitation until it is accepted", async ({ page, browser }) => {
  await watchCSP(page);
  await signIn(page, "sam@example.org");
  await page.goto("/groups");
  await page.getByRole("link", { name: "Tuesday Bible Study" }).click();
  await page.getByRole("link", { name: /Members/ }).click();
  await page.getByRole("link", { name: "Sent invitations" }).click();
  await expect(page.getByRole("heading", { name: "No recent email invitations" })).toBeVisible();
  await page.getByRole("link", { name: "Back to members" }).click();
  await page.getByLabel("Their name").fill("Drew Guest");
  await page.getByLabel("Their email").fill("drew@example.org");
  await page.getByLabel("They are 18 or older").check();
  await page.getByRole("button", { name: "Send the invitation" }).click();
  await expect(page.getByText(/Invitation sent/)).toBeVisible();
  await page.getByRole("link", { name: "Sent invitations" }).click();
  const invite = page.getByRole("listitem").filter({ hasText: "Drew Guest" });
  await expect(invite).toContainText("Waiting");
  await expect(invite).toContainText("Expires");
  await expect(page.locator("body")).not.toContainText("drew@example.org");
  await gate(page, "waiting email invitation");

  const guest = await browser.newPage();
  await guest.goto(await latestLink(guest, "drew@example.org", "invite"));
  await guest.getByLabel("I am 18 or older").check();
  await guest.getByRole("button", { name: "Accept the invitation" }).click();
  await expect(guest.getByRole("heading", { name: "Tuesday Bible Study" })).toBeVisible();
  await guest.close();

  await page.reload();
  await expect(invite).toContainText("Accepted");
  await expect(invite).not.toContainText("Expires");
  await gate(page, "accepted email invitation");
});

test("an admin can find invitations sent from Account requests", async ({ adminPage: page }) => {
  await page.goto("/admin/requests");
  await page.getByLabel("Their name").fill("Casey Guest");
  await page.getByLabel("Their email").fill("casey@example.org");
  await page.getByLabel("They are 18 or older").check();
  await page.getByRole("button", { name: "Send the invitation" }).click();
  await page.getByRole("link", { name: "Sent invitations" }).click();
  await expect(page.getByRole("listitem").filter({ hasText: "Casey Guest" })).toContainText("Waiting");
  await gate(page, "sent account invitations");
  await page.getByRole("link", { name: "Back to account requests" }).click();
  await expect(page.getByRole("heading", { name: "Account requests" })).toBeVisible();
});
