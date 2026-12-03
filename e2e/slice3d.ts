import { expect, type Page } from "@playwright/test";
import { gate } from "./gates";

// Slice 3, milestone 4: bounces and spam complaints, through the gates.
// Runs in slice 2's session after milestone 3, as Pat, an admin. The
// development outbox stands in for Postmark, so the webhook section shows,
// and the test posts the bounce Postmark would.

export async function slice3m4(page: Page) {
  await page.goto("/admin/settings");
  await expect(page.getByRole("heading", { name: "Bounces and spam complaints" })).toBeVisible();
  await gate(page, "admin settings webhook");
  await page.getByRole("button", { name: "Make a webhook secret" }).click();
  await expect(page.getByText("This is the only time these are shown")).toBeVisible();
  expect(await page.getByLabel("Webhook URL").inputValue()).toMatch(/^http:\/\/[^/]+\/hooks\/postmark$/);
  const user = await page.getByLabel("Username").inputValue();
  const password = await page.getByLabel("Password").inputValue();
  await gate(page, "admin settings webhook secret");

  // Postmark reports that Sam's address hard bounced.
  const bounce = { RecordType: "Bounce", ID: 1, Type: "HardBounce", MessageID: "e2e-1", Email: "sam@example.org", BouncedAt: new Date().toISOString() };
  expect((await page.request.post("/hooks/postmark", { data: bounce })).status()).toBe(401);
  const auth = "Basic " + Buffer.from(`${user}:${password}`).toString("base64");
  expect((await page.request.post("/hooks/postmark", { data: bounce, headers: { Authorization: auth } })).status()).toBe(200);

  await page.goto("/admin/settings");
  await expect(page.getByRole("button", { name: "Make a new secret" })).toBeVisible();
  await expect(page.getByLabel("Password")).toHaveCount(0);
  await gate(page, "admin settings webhook set");

  await expect(page.getByRole("navigation", { name: "Admin" }).getByRole("link", { name: /People 1 bouncing/ })).toBeVisible();
  await page.goto("/admin/people");
  const alerts = page.getByRole("region", { name: "Needs attention" });
  await expect(alerts).toBeVisible();
  await expect(alerts.getByText(/^Email bouncing since /)).toBeVisible();
  await gate(page, "admin people alert");
  await alerts.getByRole("link", { name: "Sam Member" }).click();
  await expect(page.getByText(/^Email bouncing since /)).toBeVisible();
  await gate(page, "admin person bouncing");
  await page.getByRole("button", { name: "Clear the bounce" }).click();
  await expect(page.getByRole("dialog")).toBeVisible();
  await gate(page, "admin person clear bounce");
  await page.getByRole("dialog").getByRole("button", { name: "Clear", exact: true }).click();
  await expect(page.getByText("Cleared. The site emails them again.")).toBeVisible();
  await expect(page.getByText(/^Email bouncing since /)).toHaveCount(0);
  await gate(page, "admin person cleared");

  await page.goto("/admin/people");
  await expect(page.getByRole("region", { name: "Needs attention" })).toHaveCount(0);
  await expect(page.getByRole("navigation", { name: "Admin" }).getByRole("link", { name: "People", exact: true })).toBeVisible();

  // Pat's own address is marked as spam: Pat's Email settings page says so
  // (R71), and Pat clears it from Pat's own person page.
  const complaint = { RecordType: "SpamComplaint", ID: 2, Type: "SpamComplaint", MessageID: "e2e-2", Email: "pat@cloverdale.example", BouncedAt: new Date().toISOString() };
  expect((await page.request.post("/hooks/postmark", { data: complaint, headers: { Authorization: auth } })).status()).toBe(200);
  await page.goto("/email");
  await expect(page.getByText("Optional email to you is paused")).toBeVisible();
  await gate(page, "email settings paused");
  await page.goto("/admin/people?q=pat%40cloverdale.example");
  await page.locator("#main").getByRole("link", { name: "Pat Admin" }).click();
  await expect(page.getByText(/^Marked our email as spam on /)).toBeVisible();
  await gate(page, "admin person complaint");
  await page.getByRole("button", { name: "Clear the spam mark" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Clear", exact: true }).click();
  await expect(page.getByText("Cleared. They get the email their settings allow again.")).toBeVisible();
  await page.goto("/email");
  await expect(page.getByText("Optional email to you is paused")).toHaveCount(0);

  // Pat unsubscribes from an announcement with the inbox's button, which
  // goes to Postmark: announcements and reminders stop (R103). Pat's Email
  // settings page offers to turn them back on; Pat's person page says so,
  // with no Clear.
  const unsubscribe = { RecordType: "SubscriptionChange", MessageID: "e2e-3", MessageStream: "broadcast", ChangedAt: new Date().toISOString(),
    Recipient: "pat@cloverdale.example", Origin: "Recipient", SuppressSending: true, SuppressionReason: "ManualSuppression" };
  expect((await page.request.post("/hooks/postmark", { data: unsubscribe, headers: { Authorization: auth } })).status()).toBe(200);
  await page.goto("/email");
  await expect(page.getByText("Announcements and reminders are stopped, because you unsubscribed from one in your email app.")).toBeVisible();
  await gate(page, "email settings broadcast stopped");
  await page.goto("/admin/people?q=pat%40cloverdale.example");
  await page.locator("#main").getByRole("link", { name: "Pat Admin" }).click();
  await expect(page.getByText(/^Unsubscribed from announcements and reminders through their email app since /)).toBeVisible();
  await expect(page.getByRole("button", { name: /^Clear/ })).toHaveCount(0);
  await gate(page, "admin person broadcast stopped");
  await page.goto("/email");
  await page.getByRole("button", { name: "Turn them back on" }).click();
  await expect(page.getByText("Turned back on. Announcements and reminders come to you again.")).toBeVisible();
  await expect(page.getByText("Announcements and reminders are stopped")).toHaveCount(0);
  await gate(page, "email settings broadcast on again");

  // The church blocks Pat's address on the broadcast stream in Postmark:
  // announcements and reminders stop, with no button, and the person page
  // says so with no Clear (R104). Reactivating it there lifts it.
  const block = { ...unsubscribe, MessageID: "e2e-4", ChangedAt: new Date().toISOString(), Origin: "Customer" };
  expect((await page.request.post("/hooks/postmark", { data: block, headers: { Authorization: auth } })).status()).toBe(200);
  await page.goto("/email");
  await expect(page.getByText("Announcements and reminders are stopped for your address. Ask an admin if you'd like them again.")).toBeVisible();
  await expect(page.getByRole("button", { name: "Turn them back on" })).toHaveCount(0);
  await gate(page, "email settings broadcast blocked");
  await page.goto("/admin/people?q=pat%40cloverdale.example");
  await page.locator("#main").getByRole("link", { name: "Pat Admin" }).click();
  await expect(page.getByText(/^Blocked from announcements and reminders in Postmark since /)).toBeVisible();
  await expect(page.getByRole("button", { name: /^Clear/ })).toHaveCount(0);
  await gate(page, "admin person broadcast blocked");
  const reactivate = { RecordType: "SubscriptionChange", MessageID: "", MessageStream: "broadcast", ChangedAt: new Date().toISOString(),
    Recipient: "pat@cloverdale.example", Origin: "Customer", SuppressSending: false };
  expect((await page.request.post("/hooks/postmark", { data: reactivate, headers: { Authorization: auth } })).status()).toBe(200);
  await page.goto("/email");
  await expect(page.getByText("Announcements and reminders are stopped")).toHaveCount(0);
}
