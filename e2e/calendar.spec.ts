import { test } from "./fixtures";
import { openHouse } from "./events";
import { expect } from "@playwright/test";
import { gate, watchCSP } from "./gates";

test.use({ site: "admin" });

test("browse, share and download a public event", async ({ adminPage: page, browser }) => {
  const saturday = await openHouse(page);
  await page.getByRole("link", { name: /^Sat, / }).first().click();
  await page.getByRole("button", { name: "Going", exact: true }).click();
  await expect(page.getByText("You're going. See you there!")).toBeVisible();

  await page.goto("/");
  await expect(page.getByRole("heading", { name: "Coming up for you" })).toBeVisible();
  const plan = page.getByRole("link", { name: /Going.*Open house/ });
  await expect(plan).toBeVisible();
  await expect(page.getByRole("heading", { level: 1 })).toHaveCSS("font-size", "24px");
  const reply = await plan.getByText("Going", { exact: true }).evaluate(label => getComputedStyle(label).color);
  const cover = plan.locator("img.invitation-cover");
  await expect(cover).toHaveAttribute("alt", "");
  const src = await cover.getAttribute("src");
  expect(src).toMatch(/^\/static\/covers\/gathering\.png\?v=/);
  await gate(page, "home coming up");
  await plan.click();
  await expect(page.locator("img.invitation-cover")).toHaveAttribute("src", src!);
  await expect(page.locator('meta[property="og:image"]')).toHaveAttribute("content", new URL(src!, page.url()).href);
  await expect(page.getByRole("button", { name: "Going", exact: true })).toHaveAttribute("aria-pressed", "true");
  await page.getByRole("link", { name: "Subscribe to my calendar" }).click();
  await expect(page).toHaveURL(/\/profile#feed$/);
  await expect(page.getByRole("heading", { name: "Calendar feed" })).toBeInViewport();
  await page.goto("/");
  await expect(page.getByRole("link", { name: "Subscribe to my calendar" })).toHaveAttribute("href", "/profile#feed");

  await page.getByRole("link", { name: "See calendar" }).click();
  await expect(page.getByRole("heading", { name: "Calendar", level: 1 })).toBeVisible();
  await expect(page.getByRole("heading", { level: 1 })).toHaveCSS("font-family", /Inter/);
  await expect(page.getByRole("link", { name: /Open house/ }).getByText("Going", { exact: true })).toHaveCSS("color", reply);
  const current = page.getByRole("link", { name: "Just mine" });
  await expect(current).toHaveCSS("background-color", await page.locator('.site-nav [aria-current="page"]').evaluate(a => getComputedStyle(a).backgroundColor));
  await expect(page.getByRole("link", { name: "Just mine" })).toHaveAttribute("aria-current", "true");
  await gate(page, "calendar just mine");
  await page.getByRole("link", { name: "Everything" }).click();
  await expect(page.getByRole("link", { name: /Open house/ }).first()).toBeVisible();
  await gate(page, "calendar agenda");
  await page.getByRole("link", { name: "Show 30 more days" }).click();
  await expect(page).toHaveURL(/days=60/);

  await page.goto(`/calendar?view=week&date=${saturday}`);
  await expect(page.getByRole("link", { name: /Open house/ })).toBeVisible();
  await gate(page, "calendar week");
  await page.getByRole("link", { name: "Next week" }).click();
  await gate(page, "calendar next week");

  await page.goto(`/calendar?view=month&date=${saturday}`);
  await expect(page.locator("#picked").getByRole("link", { name: /Open house/ })).toBeVisible();
  await gate(page, "calendar month");
  await expect(page.locator(".cal-num [aria-current]")).not.toHaveAccessibleName(/Open house/);
  await expect(page.locator(".cal-chips").getByRole("link", { name: /^Sat, .*Open house.*Going/ }).first()).toBeVisible();
  // On a phone, the month's days are buttons and the picked day is listed below.
  await page.setViewportSize({ width: 390, height: 900 });
  await expect(page.locator(".cal-daybtn[aria-current]")).toHaveAccessibleName(/Open house, Going/);
  const friday = new Date(`${saturday}T12:00:00Z`);
  friday.setUTCDate(friday.getUTCDate() - 1);
  await page.locator(`.cal-daybtn[href*="date=${friday.toISOString().slice(0, 10)}&"]`).click();
  await expect(page.locator("#picked")).not.toContainText("Open house");
  await page.locator(`.cal-daybtn[href*="date=${saturday}&"]`).click();
  await expect(page.locator("#picked").getByRole("link", { name: /Open house/ })).toBeVisible();
  await expect(page.locator(".cal-daybtn[aria-current=true]")).toHaveCount(1);
  await gate(page, "calendar month picked day");

  // The date page: Add to calendar downloads the one date; Share offers its link.
  await page.locator("#picked").getByRole("link", { name: /Open house/ }).click();
  const add = page.getByRole("link", { name: "Add to calendar" });
  await expect(add).toBeVisible();
  const ics = await page.request.get((await add.getAttribute("href"))!);
  expect(ics.headers()["content-type"]).toBe("text/calendar; charset=utf-8");
  expect(await ics.text()).toContain("SUMMARY:Open house");
  await expect(page.getByLabel("Link to this date")).toHaveValue(page.url().split("?")[0]);
  await expect(page.locator("#share-copy")).toBeVisible();
  await expect(page.getByLabel("Link to this date")).toBeHidden();
  await gate(page, "date add to calendar and share");

  const link = page.getByLabel("Link to this date");
  const status = page.locator("#share-status");
  await expect(status).toHaveRole("status");
  await expect(status).not.toHaveCSS("display", "none");
  await page.evaluate(() => {
    Object.defineProperty(navigator, "clipboard", { value: {
      writeText: async (url: string) => { if (url !== location.href.split("?")[0]) throw new Error("Wrong date"); },
    } });
  });
  await page.getByRole("button", { name: "Copy link" }).click();
  await expect(status).toHaveText("Link copied.");
  await expect(link).toBeHidden();

  // A blocked clipboard still leaves the date link ready to copy by hand.
  await page.evaluate(() => {
    navigator.clipboard.writeText = async () => { throw new Error("Denied"); };
  });
  await page.locator("#share-copy").click();
  await expect(link).toBeFocused();

  // Cancelling a native share is routine. Only a failure needs recovery.
  await page.addInitScript(() => {
    navigator.share = async () => { throw new DOMException("Cancelled", "AbortError"); };
  });
  await page.reload();
  const share = page.getByRole("button", { name: "Share", exact: true });
  await share.click();
  await expect(link).toBeHidden();
  await page.evaluate(() => {
    navigator.share = async () => { throw new DOMException("Denied", "NotAllowedError"); };
  });
  await share.click();
  await expect(link).toBeFocused();

  const plain = await browser.newPage({ javaScriptEnabled: false });
  await plain.goto(page.url());
  await expect(plain.getByLabel("Link to this date")).toBeVisible();
  await expect(plain.getByRole("link", { name: "RSVP as a guest" })).toBeVisible();
  await plain.close();

  const visitor = await (await browser.newContext()).newPage();
  await watchCSP(visitor);
  await visitor.goto("/");
  await expect(visitor.getByRole("heading", { name: /^Welcome to / })).toBeVisible();
  await expect(visitor.getByRole("link", { name: /Open house/ })).toBeVisible();
  await gate(visitor, "home signed out with events");
  await visitor.getByRole("link", { name: "Browse public events" }).click();
  await expect(visitor.getByRole("link", { name: "Just mine" })).toHaveCount(0);
  await gate(visitor, "calendar signed out");
  await visitor.goto(`/calendar?view=month&date=${saturday}`);
  await gate(visitor, "calendar month signed out");
});

test("navigate between sections and change calendar views without losing the selected day", async ({ adminPage: page }) => {
  await page.goto("/");
  const main = page.getByRole("navigation", { name: "Main" });
  const tabs = page.getByRole("navigation", { name: "Tabs" });
  await expect(main.locator("[aria-current]")).toHaveText("Home");
  await main.getByRole("link", { name: "Groups", exact: true }).click();
  await expect(main.locator("[aria-current]")).toHaveText("Groups");
  await page.getByRole("link", { name: "Start a group" }).first().click();
  await expect(main.locator("[aria-current]")).toHaveText("Groups");
  await page.setViewportSize({ width: 320, height: 740 });
  await expect(tabs.locator("[aria-current]")).toHaveText("Groups");
  await tabs.getByRole("link", { name: "Calendar" }).click();
  await expect(tabs.locator("[aria-current]")).toHaveText("Calendar");
  await page.getByRole("link", { name: "Just mine" }).click();
  const day = new URL(page.url()).searchParams.get("date");
  const views = page.getByRole("navigation", { name: "Calendar view" });
  for (const name of ["Month", "Week", "Agenda"]) {
    await views.getByRole("link", { name, exact: true }).click();
    await expect(views.locator("[aria-current]")).toHaveText(name);
    const url = new URL(page.url());
    expect(url.searchParams.get("date")).toBe(day);
    expect(url.searchParams.get("mine")).toBe("1");
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(320);
    await page.evaluate(() => { document.documentElement.style.fontSize = "200%"; });
    for (const filter of await page.locator(".calendar-tools a").all()) {
      const box = await filter.boundingBox();
      expect(box!.x + box!.width).toBeLessThanOrEqual(320);
    }
    if (name === "Month") {
      await expect(page.getByRole("columnheader", { name: "Wednesday" })).toBeVisible();
      expect(await page.getByRole("columnheader").evaluateAll(cells => cells.every(cell => cell.scrollWidth <= cell.clientWidth))).toBe(true);
    }
  }
  await tabs.getByRole("link", { name: "You" }).click();
  await expect(tabs.locator("[aria-current]")).toHaveText("You");
  const signOut = page.getByRole("button", { name: "Sign out" });
  await expect(signOut).toBeInViewport();
  await signOut.click();
  await expect(page.getByRole("heading", { name: "Sign in", exact: true })).toBeVisible();
});
