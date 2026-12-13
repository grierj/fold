import { test } from "./fixtures";
import { expect } from "@playwright/test";
import { latestLink } from "./session";
import { cspViolations, gate, watchCSP } from "./gates";
import { keepSecret, nextCode, wrongCode } from "./totp";

const admin = "pat@cloverdale.example";

test("set up a new site, enroll, sign in and reject reused links", async ({ page, context, browser, setupCode }) => {
  // A second browser stands in for a mail scanner or another device: it sees an
  // emailed link's button page, while the browser that asked for the link is
  // signed in by opening it.
  const elsewhere = await (await browser.newContext()).newPage();
  await watchCSP(elsewhere);
  await watchCSP(page);

  await page.goto("/");
  await expect(page).toHaveURL(/\/setup$/);
  await gate(page, "setup code");

  await page.getByLabel("Setup code").fill("AAAA-BBBB-CCCC-DDDD");
  await page.getByRole("button", { name: "Continue" }).click();
  await expect(page.getByText("That code does not match")).toBeVisible();
  await gate(page, "setup code wrong");

  await page.getByLabel("Setup code").fill(setupCode);
  await page.getByRole("button", { name: "Continue" }).click();
  await expect(page.getByRole("heading", { name: "Set up your site" })).toBeVisible();
  await gate(page, "setup form");

  await page.getByRole("button", { name: "Send the test message" }).click();
  await expect(page.getByText("Check these, then try again")).toBeVisible();
  await gate(page, "setup form errors");

  await page.getByLabel("Church name").fill("Cloverdale Church of God");
  await page.getByLabel("Time zone").selectOption("America/Boise");
  await page.getByLabel("Your name").fill("Pat Admin");
  await page.getByLabel("Your email").fill(admin);
  await page.getByLabel("I am 18 or older").check();
  await page.getByLabel("Development outbox").check();
  await page.getByLabel("Send email from").fill("office@cloverdale.example");
  await page.getByRole("button", { name: "Send the test message" }).click();
  await expect(page.getByRole("heading", { name: "Check your email" })).toBeVisible();
  // The status updates itself (htmx polling) once the job has sent it.
  await expect(page.getByText("We sent the test message")).toBeVisible({ timeout: 15_000 });
  await gate(page, "setup sent");

  const setupLink = await latestLink(page, admin);
  await gate(page, "dev outbox");
  await elsewhere.goto(setupLink);
  await expect(elsewhere.getByRole("heading", { name: "Finish setting up" })).toBeVisible();
  await gate(elsewhere, "setup link");
  await page.goto(setupLink);
  await expect(page.getByRole("heading", { name: /^Good (morning|afternoon|evening), Pat Admin$/ })).toBeVisible();
  await expect(page.getByText("You're not in any groups yet")).toBeVisible();
  await gate(page, "home signed in");
  await expect(page.getByRole("link", { name: "Find a group" })).toHaveAttribute("href", "/groups");
  await expect(page.getByRole("link", { name: "Browse events" })).toHaveAttribute("href", "/calendar");

  // The first admin page asks the first admin to set up the authenticator app, and
  // then opens.
  await page.goto("/admin/gallery");
  await expect(page.getByRole("heading", { name: "Set up your authenticator app" })).toBeVisible();
  await gate(page, "authenticator setup start");
  await page.getByRole("button", { name: "Set it up" }).click();
  await expect(page.getByRole("img", { name: "QR code to scan with your authenticator app" })).toBeVisible();
  await expect(page.locator("#secret")).toHaveText(/^([A-Z2-7]{4} ){7}[A-Z2-7]{4}$/);
  await gate(page, "authenticator setup qr");
  keepSecret(admin, await page.locator("#secret").innerText());
  await page.getByLabel("Code from the app").fill(wrongCode(admin));
  await page.getByRole("button", { name: "Turn it on" }).click();
  await expect(page.getByText("That code didn't work.")).toBeVisible();
  await gate(page, "authenticator setup wrong code");
  await page.getByLabel("Code from the app").fill(await nextCode(admin));
  await page.getByRole("button", { name: "Turn it on" }).click();
  await expect(page.getByRole("heading", { name: "Your recovery codes" })).toBeVisible();
  await expect(page.getByRole("list", { name: "Recovery codes" }).getByRole("listitem")).toHaveCount(10);
  await expect(page.getByRole("button", { name: "Print them" })).toBeVisible();
  await gate(page, "authenticator recovery codes");
  await page.getByRole("link", { name: "I've saved them, continue" }).click();

  // The gallery: every control, and a fragment update under the strict policy.
  await expect(page).toHaveURL(/\/admin\/gallery$/);
  const covers = page.locator("#g-covers img");
  await expect(covers).toHaveCount(9);
  await covers.evaluateAll(images => Promise.all(images.map(image => (image as HTMLImageElement).decode())));
  await gate(page, "gallery");
  const toggle = page.locator("#g-toggle");
  await toggle.getByRole("button", { name: "Remind me" }).click();
  await expect(toggle.getByRole("status")).toHaveText(/Saved/);
  await expect(toggle.getByRole("button", { name: "Remind me" })).toHaveAttribute("aria-pressed", "true");
  await page.getByRole("button", { name: "More" }).click();
  await expect(page.getByRole("link", { name: "Edit" })).toBeVisible();
  await page.keyboard.press("Escape");
  await page.getByRole("button", { name: "Delete this" }).click();
  await expect(page.getByRole("dialog", { name: "Delete this group?" })).toBeVisible();
  await page.getByRole("button", { name: "Keep it" }).click();
  await expect(page.getByRole("dialog")).toBeHidden();
  expect(await cspViolations(page)).toEqual([]);

  await page.goto("/no-such-page");
  await gate(page, "not found");

  await page.goto("/");
  await page.getByRole("button", { name: "Sign out" }).click();
  await expect(page.getByText("You're signed out.")).toBeVisible();
  await gate(page, "signed out");

  await page.goto("/");
  await gate(page, "home signed out");

  await page.goto("/signin");
  await page.getByLabel("Email").fill("not an address");
  await page.getByRole("button", { name: "Email me a sign-in link" }).click();
  await gate(page, "sign in error");
  await page.getByLabel("Email").fill(admin);
  await page.getByRole("button", { name: "Email me a sign-in link" }).click();
  await expect(page.getByRole("heading", { name: "Check your email" })).toBeVisible();
  await gate(page, "sign in sent");

  const signin = await latestLink(page, admin, "l", setupLink);
  await elsewhere.goto(signin);
  await gate(elsewhere, "sign in link");
  await page.goto(signin);
  await expect(page.getByRole("heading", { name: /^Good (morning|afternoon|evening), Pat Admin$/ })).toBeVisible();

  await page.goto(signin);
  await expect(page.getByText("This link no longer works")).toBeVisible();
  await gate(page, "link used");

  await page.goto("/signin");
  await context.clearCookies();
  await page.getByLabel("Email").fill(admin);
  await page.getByRole("button", { name: "Email me a sign-in link" }).click();
  await expect(page.getByRole("heading", { name: "That page was out of date" })).toBeVisible();
  await gate(page, "stale form");
});
