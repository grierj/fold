import { expect } from "@playwright/test";
import { test } from "./fixtures";
import { gate, watchCSP } from "./gates";
import { signIn } from "./session";

test.use({ site: "members" });

test("a leader writes to one member without learning their address", async ({ page }) => {
  await watchCSP(page);
  await signIn(page, "sam@example.org");
  await page.goto("/groups");
  await page.getByRole("link", { name: "Tuesday Bible Study" }).click();
  await page.getByRole("link", { name: /Members/ }).click();
  await expect(page.locator('a[href^="mailto:"]')).toHaveCount(0);
  await expect(page.getByText("noor@example.org")).toHaveCount(0);
  await page.getByRole("link", { name: "Message Noor Import" }).click();
  await expect(page.getByRole("heading", { name: "Message Noor Import" })).toBeVisible();
  await expect(page.getByText(/sealed audit log/)).toBeVisible();
  await gate(page, "individual message");
  await page.getByLabel("Subject").fill("Tuesday rides");
  await page.getByRole("button", { name: "Send message" }).click();
  await expect(page.getByText("Check these, then try again")).toBeVisible();
  await expect(page.getByLabel("Subject")).toHaveValue("Tuesday rides");
  await page.getByLabel("Message", { exact: true }).fill("Would you like a ride?");
  await page.getByRole("button", { name: "Send message" }).click();
  await expect(page.getByText(/Message queued/)).toBeVisible();
  await expect.poll(async () => {
    await page.goto("/dev/outbox");
    return page.locator("li", { hasText: "Would you like a ride?" }).allTextContents();
  }).toEqual([expect.stringContaining("To noor@example.org")]);
});
