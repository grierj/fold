import { expect } from "@playwright/test";
import { day } from "./events";
import { test } from "./fixtures";
import { gate, watchCSP } from "./gates";
import { latestLink } from "./session";

test.use({ site: "group" });

test("follow an evening meeting from the directory through sign-in and joining", async ({ adminPage: admin, browser }) => {
  await admin.goto("/groups/new");
  await admin.getByLabel("Name").fill("Young Adults");
  await admin.getByLabel("About the group").fill("Come for supper and a game. Bring a friend.");
  await admin.getByLabel("Public").check();
  await admin.getByRole("button", { name: "Start the group" }).click();
  await expect(admin.getByRole("heading", { name: "Young Adults" })).toBeVisible();
  const group = new URL(admin.url()).pathname;
  // The neutral group name picks the artwork before any meetings exist.
  const cover = await admin.locator(".hero img").getAttribute("src");
  expect(cover).toMatch(/^\/static\/covers\/gathering\.png\?v=/);
  for (const [title, time] of [["Coffee", "08:00"], ["Game night", "18:30"]]) {
    await admin.goto(group + "/events/new");
    await admin.getByLabel("Title").fill(title);
    await admin.getByLabel("Date", { exact: true }).fill(day(5));
    await admin.getByLabel("Starts at").fill(time);
    await admin.getByLabel("Where").fill("Room 6");
    await admin.locator("summary", { hasText: "More options" }).click();
    await admin.getByLabel("Public").check();
    await admin.getByRole("button", { name: "Schedule it" }).click();
    await expect(admin.getByText("Your event is scheduled.")).toBeVisible();
  }

  const context = await browser.newContext({ viewport: { width: 390, height: 844 } });
  const visitor = await context.newPage();
  await watchCSP(visitor);
  await visitor.goto("/groups");
  await expect(visitor.getByRole("heading", { level: 1 })).toHaveCSS("font-family", /Inter/);
  await expect(visitor.getByText("Find a group that fits your week.")).toHaveCount(0);
  await visitor.getByLabel("Search groups").fill("supper");
  await visitor.getByLabel("Meets on").selectOption("fri");
  await visitor.getByLabel("Time of day").selectOption("evening");
  await visitor.getByRole("button", { name: "Search" }).click();
  await expect(visitor.getByRole("heading", { name: "1 group" })).toBeVisible();
  await expect(visitor.getByText(/Next match: Fri, .*6:30 pm/)).toBeVisible();
  await expect(visitor.getByRole("link", { name: "Clear search" })).toHaveAttribute("href", "/groups?day=fri&time=evening");
  await expect(visitor.getByRole("link", { name: "Clear filters" })).toHaveAttribute("href", "/groups?q=supper");
  await expect(visitor.getByRole("search", { name: "Find a group" })).toBeVisible();
  for (const label of ["Meets on", "Time of day"]) {
    await expect(visitor.getByLabel(label)).toHaveAccessibleDescription(/eight weeks.*noon.*5 pm/);
  }
  const signIn = await visitor.getByRole("link", { name: "Sign in", exact: true }).getAttribute("href");
  expect(new URL(signIn!, visitor.url()).searchParams.get("next")).toBe("/groups?day=fri&time=evening");
  const card = visitor.getByRole("listitem").filter({ hasText: "Young Adults" });
  await expect(card).not.toContainText("→");
  await expect(card.locator("img")).toHaveAttribute("src", cover!);
  await expect(card.locator("img")).toHaveAttribute("alt", "");
  await card.locator("img").evaluate(img => (img as HTMLImageElement).decode());
  // Even the widest single-column cards keep their artwork compact.
  await visitor.setViewportSize({ width: 639, height: 844 });
  expect(await card.locator("img").evaluate(img => img.clientHeight)).toBeLessThanOrEqual(96);
  await gate(visitor, "directory evening match");

  // Tap the corner of the illustration, away from the title.
  await visitor.setViewportSize({ width: 390, height: 844 });
  await card.click({ position: { x: 24, y: 24 } });
  const match = group + "?day=fri&time=evening";
  await expect(visitor).toHaveURL(match);
  await expect(visitor.locator(".hero img")).toHaveAttribute("src", cover!);
  await expect(visitor.locator('meta[property="og:image"]')).toHaveAttribute("content", new URL(cover!, visitor.url()).href);
  const meeting = visitor.getByRole("link", { name: /Game night.*Fri, .*6:30.*Room 6/ });
  await expect(meeting).toBeVisible();
  await expect(visitor.getByRole("heading", { level: 1 })).toHaveCSS("font-family", /Georgia/);
  // The date tile supplies the visible day. The link still reads it aloud.
  await expect(meeting.getByText(/^Fri, /)).toHaveCSS("position", "absolute");
  await expect(meeting).toHaveCSS("border-width", "0px");
  await expect(visitor.getByText("Coffee")).toHaveCount(0);
  await gate(visitor, "group matching meetings");
  await visitor.getByRole("link", { name: "Sign in to join" }).click();
  await visitor.getByLabel("Email").fill("sam@example.org");
  await visitor.getByRole("button", { name: "Email me a sign-in link" }).click();
  await expect(visitor.getByRole("heading", { name: "Check your email" })).toBeVisible();
  await visitor.goto(await latestLink(admin, "sam@example.org"));
  await expect(visitor).toHaveURL(match);
  await visitor.getByRole("button", { name: "Join", exact: true }).click();
  await expect(visitor.getByText("You joined the group.")).toBeVisible();
  await expect(visitor.getByRole("link", { name: /Members \(2\)/ })).toBeVisible();
  await expect(visitor.getByText("Coffee")).toHaveCount(0);
  await visitor.getByRole("link", { name: "Clear filters" }).click();
  await expect(visitor.getByRole("link", { name: /Coffee/ })).toBeVisible();
  await visitor.goto("/");
  const shortcut = visitor.getByRole("link", { name: "Young Adults", exact: true });
  await expect(shortcut.locator("img")).toHaveAttribute("src", cover!);
  await visitor.setViewportSize({ width: 320, height: 844 });
  await visitor.evaluate(() => { document.documentElement.style.fontSize = "200%"; });
  expect(await shortcut.evaluate(link => link.querySelector("img")!.clientWidth / link.clientWidth)).toBeLessThan(0.3);
  await context.close();
});
