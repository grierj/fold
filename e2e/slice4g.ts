import { expect, type Browser, type Page } from "@playwright/test";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { gate, watchCSP } from "./gates";
import { signIn } from "./session";
import { giveCode, setUp } from "./totp";

// Slice 4, milestone 7: asking for the audit log, through the gates. Runs in
// slice 2's session after milestone 6, as Pat, the only admin. With the
// office email cleared, the ask page says to set it first. Ada, invited
// now, is made a second admin, and both are dated a month back so she may
// approve (R99); Pat asks about Ivy, every admin page says so, Ada
// approves in the dialog, and Pat downloads the release once. Ada is then
// removed as an admin again.

const pat = "pat@cloverdale.example";
const ada = "ada@example.org";

// aMonth dates the admins' promotions a month back. The gates run on the
// real clock, so the 30 days an admin needs before approving (R99) are
// written into the database as a month would leave them.
function aMonth(...emails: string[]) {
  const db = new DatabaseSync(join(process.env.E2E_DATA_DIR!, "app.db"));
  db.exec("PRAGMA busy_timeout = 10000");
  const age = db.prepare("UPDATE people SET admin_since = admin_since - 31 * 86400 WHERE email = ?");
  for (const e of emails) age.run(e);
  db.close();
}

// fresh gives Pat's code again when the page asks for it first.
async function fresh(page: Page) {
  const code = page.getByRole("link", { name: "Enter your code" });
  if (await code.isVisible()) {
    await code.click();
    await giveCode(page, pat);
  }
}

async function churchOffice(page: Page, office: string) {
  await page.goto("/admin/settings");
  await page.getByLabel("Office email").fill(office);
  await page.getByRole("region", { name: "Your church" }).getByRole("button", { name: "Save" }).click();
  await expect(page.getByText("Saved.")).toBeVisible();
}

export async function slice4m7(page: Page, browser: Browser) {
  await churchOffice(page, "");
  await page.getByRole("link", { name: "Ask for the audit log" }).click();
  await expect(page.getByText("First, add the church office's email")).toBeVisible();
  await gate(page, "admin audit no office");
  await churchOffice(page, "office@cloverdale.example");

  // Ada becomes a second admin, so a request waits for her.
  await page.goto("/admin/requests");
  await page.getByLabel("Their name").fill("Ada Approver");
  await page.getByLabel("Their email").fill(ada);
  await page.getByLabel("They are 18 or older").check();
  await page.getByRole("button", { name: "Send the invitation" }).click();
  await page.goto("/dev/outbox");
  const text = await page.locator("li", { hasText: `To ${ada}` }).filter({ hasText: "/invite/" }).first().locator("[data-outbox-text]").innerText();
  const adaPage = await (await browser.newContext()).newPage();
  await watchCSP(adaPage);
  await adaPage.goto(text.match(/http:\/\/[^\s]+\/invite\/[A-Za-z0-9_-]{43}/)![0]);
  await adaPage.getByLabel("I am 18 or older").check();
  await adaPage.getByRole("button", { name: "Accept the invitation" }).click();
  await page.goto("/admin/people?q=ada%40example.org");
  await page.getByRole("link", { name: "Ada Approver" }).click();
  await page.getByRole("button", { name: "Make an admin" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Make an admin" }).click();
  await expect(page.getByText("They're an administrator now")).toBeVisible();
  await signIn(adaPage, ada);
  await adaPage.goto("/admin/requests");
  await setUp(adaPage, ada);
  aMonth(pat, ada);

  // Pat asks.
  await page.goto("/admin/audit");
  await fresh(page);
  await expect(page.getByRole("heading", { name: "Ask for the audit log" })).toBeVisible();
  await gate(page, "admin audit ask");
  await page.getByRole("button", { name: "Ask for the audit log" }).click();
  await expect(page.getByText("Choose why you're asking.").first()).toBeVisible();
  await gate(page, "admin audit ask errors");
  await page.getByLabel("A safeguarding concern").check();
  await page.getByLabel("Everything about one person").check();
  await page.getByLabel("The person").selectOption({ label: "Ivy Admin (ivy@example.org)" });
  await page.getByRole("button", { name: "Ask for the audit log" }).click();
  await expect(page.getByRole("heading", { name: "A request to open the audit log" })).toBeVisible();
  await expect(page.getByText("Waiting for another administrator to approve or refuse it.")).toBeVisible();
  await expect(page.getByText(/Pat Admin asked for the audit log on .* \(a safeguarding concern\)\./)).toBeVisible();
  await gate(page, "admin audit request waiting");
  const request = page.url();
  await page.goto("/admin/people");
  await expect(page.getByRole("link", { name: "See the request" })).toBeVisible();
  await gate(page, "admin audit notice on admin pages");

  // Ada approves, in the dialog.
  await adaPage.goto(request);
  await adaPage.getByRole("button", { name: "Approve" }).click();
  await expect(adaPage.getByRole("dialog", { name: "Approve this request?" })).toBeVisible();
  await gate(adaPage, "admin audit approve dialog");
  await adaPage.getByRole("dialog").getByRole("button", { name: "Approve" }).click();
  await expect(adaPage.getByText("Ada Approver approved Pat Admin's request")).toBeVisible();

  // Pat downloads it once.
  await page.goto(request);
  await expect(page.getByText("It's ready. Only you can download it")).toBeVisible();
  await fresh(page);
  await gate(page, "admin audit release");
  const [file] = await Promise.all([page.waitForEvent("download"), page.getByRole("button", { name: "Download", exact: true }).click()]);
  expect(file.suggestedFilename()).toBe("fold-audit-log.jsonl");
  await page.goto(request);
  await expect(page.getByText("Pat Admin downloaded the entries about Ivy Admin")).toBeVisible();
  await gate(page, "admin audit downloaded");

  await page.goto("/admin/people?q=ada%40example.org");
  await page.getByRole("link", { name: "Ada Approver" }).click();
  await page.getByRole("button", { name: "Remove as admin" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Remove as admin" }).click();
  await expect(page.getByText("They're no longer an administrator")).toBeVisible();
}
