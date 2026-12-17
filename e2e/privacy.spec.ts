import { test } from "./fixtures";
import { expect } from "@playwright/test";
import { gate, watchCSP } from "./gates";

test.use({ site: "admin" });

test("publish and restore the default privacy page", async ({ adminPage: page, browser }) => {
  const stranger = await (await browser.newContext()).newPage();
  await watchCSP(stranger);
  await stranger.goto("/groups");
  await stranger.getByRole("contentinfo").getByRole("link", { name: "Privacy" }).click();
  await expect(stranger.getByRole("heading", { name: "Privacy", level: 1 })).toBeVisible();
  await expect(stranger.getByText("Cloverdale Church of God runs this site for its groups and events.")).toBeVisible();
  await expect(stranger.getByText(/^Last updated /)).toBeVisible();
  await gate(stranger, "privacy");
  await stranger.getByRole("contentinfo").getByRole("link", { name: "Terms" }).click();
  await expect(stranger.getByRole("heading", { name: "Terms", level: 1 })).toBeVisible();
  await expect(stranger.getByText(/Write to office@cloverdale\.example with any question about these terms\./)).toBeVisible();
  await gate(stranger, "terms");

  await page.goto("/admin/settings");
  await page.setViewportSize({ width: 390, height: 700 });
  await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
  const tabsBox = await page.getByRole("navigation", { name: "Tabs" }).boundingBox();
  const privacyBox = await page.getByRole("contentinfo").getByRole("link", { name: "Privacy" }).boundingBox();
  const termsBox = await page.getByRole("contentinfo").getByRole("link", { name: "Terms" }).boundingBox();
  expect(tabsBox && privacyBox && termsBox).toBeTruthy();
  expect(privacyBox!.y + privacyBox!.height).toBeLessThanOrEqual(tabsBox!.y);
  expect(termsBox!.y + termsBox!.height).toBeLessThanOrEqual(tabsBox!.y);
  await page.getByRole("contentinfo").getByRole("link", { name: "Privacy" }).click();
  await expect(page.getByRole("heading", { name: "Privacy", level: 1 })).toBeVisible();

  await page.goto("/admin/settings");
  await page.getByRole("link", { name: "Edit the privacy page" }).click();
  await expect(page.getByRole("heading", { name: "Edit the privacy page" })).toBeVisible();
  await expect(page.getByText("This is the template")).toBeVisible();
  await gate(page, "admin privacy edit");
  const text = page.getByLabel("The privacy page");
  await text.fill("");
  await page.getByRole("button", { name: "Save" }).click();
  await expect(page.getByText("Write the page, or use the template again.").first()).toBeVisible();
  await gate(page, "admin privacy edit error");
  await text.fill("Cloverdale keeps your name and email.\n\nQuestions? See https://cloverdale.example/contact.");
  await page.getByRole("button", { name: "Save" }).click();
  await expect(page.getByText("Saved.")).toBeVisible();
  await gate(page, "admin privacy saved");

  await stranger.goto("/privacy");
  await expect(stranger.getByText("Cloverdale keeps your name and email.")).toBeVisible();
  await expect(stranger.getByRole("link", { name: "https://cloverdale.example/contact" })).toHaveAttribute("href", "https://cloverdale.example/contact");

  await page.getByRole("button", { name: "Use the template again" }).click();
  await expect(page.getByRole("dialog", { name: "Use the template again?" })).toBeVisible();
  await gate(page, "admin privacy template dialog");
  await page.getByRole("dialog").getByRole("button", { name: "Use the template" }).click();
  await expect(page.getByText("Saved. The page shows the template again.")).toBeVisible();
  await stranger.goto("/privacy");
  await expect(stranger.getByText("Cloverdale Church of God runs this site for its groups and events.")).toBeVisible();
});
