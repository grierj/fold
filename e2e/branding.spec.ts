import { expect } from "@playwright/test";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { openHouse } from "./events";
import { test } from "./fixtures";
import { expectNoOverlap, gate, watchCSP } from "./gates";
import { latestLink } from "./session";

// "import" seeds an active admin, a pending person (so the mobile Admin badge
// shows a live count), and a group.
test.use({ site: "import" });

const bannerFile = resolve(dirname(fileURLToPath(import.meta.url)), "..", "docs", "examples", "cloverdale-banner.png");

test("an admin uploads a church banner that replaces the header text across desktop, phone, large text, forced colors, and guest views", async ({ adminPage: page, browser }) => {
  await page.goto("/admin/settings");
  await page.getByLabel("Banner with your church name").check();
  await page.getByLabel("Image file").setInputFiles(bannerFile);
  await page.getByRole("button", { name: "Upload image" }).click();

  await expect(page.getByText("Banner updated.")).toBeVisible();
  await expect(page.getByAltText("Current church banner")).toBeVisible();
  await gate(page, "settings with banner");

  // Header shows the banner image (900x200) and keeps the church name as the link's accessible name.
  await page.goto("/");
  const brandLink = page.getByRole("banner").getByRole("link", { name: "Cloverdale Church of God", exact: true });
  await expect(brandLink).toBeVisible();
  const bannerImg = brandLink.locator("img.site-banner");
  await expect(bannerImg).toBeVisible();
  const dims = await bannerImg.evaluate((el: HTMLImageElement) => ({ w: el.naturalWidth, h: el.naturalHeight }));
  expect(dims).toEqual({ w: 900, h: 200 });
  await gate(page, "home with banner");

  // On a 390px phone with a pending Admin badge, the banner and Admin link stay clear of each other.
  await page.setViewportSize({ width: 390, height: 844 });
  const mobileAdmin = page.getByRole("banner").locator(".sm\\:hidden a.site-admin");
  await expect(mobileAdmin).toBeVisible();
  await expectNoOverlap([brandLink, mobileAdmin], "phone header banner and admin badge");

  // At 200% text zoom on a 390px phone, there is no horizontal overflow and no overlap.
  await page.evaluate(() => { document.documentElement.style.fontSize = "200%"; });
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  expect(overflow).toBeLessThanOrEqual(0);
  await expectNoOverlap([brandLink, mobileAdmin], "phone 200% text header banner and admin badge");
  await page.evaluate(() => { document.documentElement.style.fontSize = ""; });

  // Forced colors falls back to the church name text while keeping a single accessible name.
  await page.emulateMedia({ forcedColors: "active" });
  await expect(bannerImg).toBeHidden();
  await expect(brandLink.locator(".site-banner-fallback")).toBeVisible();
  await expect(page.getByRole("banner").getByRole("link", { name: "Cloverdale Church of God", exact: true })).toBeVisible();
  await page.emulateMedia({ forcedColors: "none" });

  // Guest view on a 390px phone keeps the banner and Sign out on the same row without overlap.
  await page.setViewportSize({ width: 1280, height: 900 });
  await openHouse(page);
  await page.getByRole("link", { name: /^Sat, / }).first().click();
  const date = page.url().split("?")[0];

  const guestContext = await browser.newContext();
  try {
    const guest = await guestContext.newPage();
    await watchCSP(guest);
    await guest.goto(date + "/guest");
    await guest.getByLabel("Your name").fill("Vera Visitor");
    await guest.getByLabel("Your email").fill("vera-banner@example.org");
    await guest.getByLabel("I am 18 or older").check();
    await guest.getByRole("button", { name: "Email me a link to confirm" }).click();
    await expect(guest.getByRole("heading", { name: "Check your email" })).toBeVisible();
    await guest.goto(await latestLink(page, "vera-banner@example.org", "l"));
    await expect(guest.getByText("You're going.")).toBeVisible();
    await guest.setViewportSize({ width: 390, height: 844 });
    const guestBrand = guest.getByRole("banner").getByRole("link", { name: "Cloverdale Church of God", exact: true });
    const signOut = guest.getByRole("banner").getByRole("button", { name: "Sign out" });
    const [brandBox, signOutBox] = await expectNoOverlap([guestBrand, signOut], "guest phone header banner and sign out");
    expect(signOutBox.y).toBeLessThan(brandBox.y + brandBox.height);

    // Guest header at 200% text on a narrow phone stays free of overflow and overlap.
    await guest.evaluate(() => { document.documentElement.style.fontSize = "200%"; });
    const guestOverflow = await guest.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
    expect(guestOverflow).toBeLessThanOrEqual(0);
    await expectNoOverlap([guestBrand, signOut], "guest phone 200% text banner and sign out");
    await guest.evaluate(() => { document.documentElement.style.fontSize = ""; });

    await gate(guest, "guest date with banner");
  } finally {
    await guestContext.close();
  }

  // Even a very narrow banner image keeps at least a 44x44 tap target on the header link.
  const narrowPNG = Buffer.from(
    "iVBORw0KGgoAAAANSUhEUgAAAAEAAAAKCAYAAAB10jRKAAAAEElEQVR4nGMw8Xb9z0AKAQCs6BGfgHay5AAAAABJRU5ErkJggg==",
    "base64",
  );
  await page.goto("/admin/settings");
  await page.getByLabel("Banner with your church name").check();
  await page.getByLabel("Image file").setInputFiles({ name: "narrow.png", mimeType: "image/png", buffer: narrowPNG });
  await page.getByRole("button", { name: "Upload image" }).click();
  await expect(page.getByText("Banner updated.")).toBeVisible();
  const narrowBox = await page.getByRole("banner").getByRole("link", { name: "Cloverdale Church of God", exact: true }).boundingBox();
  expect(narrowBox).not.toBeNull();
  expect(narrowBox!.width).toBeGreaterThanOrEqual(43.5);
  expect(narrowBox!.height).toBeGreaterThanOrEqual(43.5);

  // Removing the banner restores the default Fold mark and visible church name text.
  await page.getByRole("button", { name: "Remove image" }).click();
  await expect(page.getByText("Header image removed.")).toBeVisible();
  await expect(page.getByRole("banner").locator("img.site-banner")).toHaveCount(0);
  await expect(page.getByRole("banner").getByText("Cloverdale Church of God")).toBeVisible();
});
