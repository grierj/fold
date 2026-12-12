import { test } from "./fixtures";
import { expect, type Page } from "@playwright/test";
import { gate, watchCSP } from "./gates";
import { signIn } from "./session";
import { giveCode, setUp } from "./totp";

const pat = "pat@cloverdale.example";
const ada = "ada@example.org";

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

test.use({ site: "audit" });

test("require a second administrator to release the audit log", async ({ adminPage: page, browser }) => {
  await churchOffice(page, "");
  await page.getByRole("link", { name: "Ask for the audit log" }).click();
  await expect(page.getByText("First, add the church office's email")).toBeVisible();
  await gate(page, "admin audit no office");
  await churchOffice(page, "office@cloverdale.example");

  const adaPage = await (await browser.newContext()).newPage();
  await watchCSP(adaPage);
  await signIn(adaPage, ada);
  await adaPage.goto("/admin/requests");
  await setUp(adaPage, ada);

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

  await adaPage.goto(request);
  await adaPage.getByRole("button", { name: "Approve" }).click();
  await expect(adaPage.getByRole("dialog", { name: "Approve this request?" })).toBeVisible();
  await gate(adaPage, "admin audit approve dialog");
  await adaPage.getByRole("dialog").getByRole("button", { name: "Approve" }).click();
  await expect(adaPage.getByText("Ada Approver approved Pat Admin's request")).toBeVisible();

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
});
