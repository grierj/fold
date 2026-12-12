import { test } from "./fixtures";
import { expect } from "@playwright/test";
import { gate, watchCSP } from "./gates";
import { latestLink, signIn } from "./session";

const sam = "sam@example.org";
const samNew = "sam.new@example.org";

test.use({ site: "group" });

test("manage administrators and confirm or undo an email change", async ({ adminPage: page, browser }) => {
  await page.goto("/admin/people?q=sam%40example.org");
  await page.getByRole("link", { name: "Sam Member" }).click();
  await expect(page.getByRole("heading", { name: "Administrator" })).toBeVisible();
  await gate(page, "admin person make admin");
  await page.getByRole("button", { name: "Make an admin" }).click();
  await expect(page.getByRole("dialog")).toBeVisible();
  await gate(page, "admin person make admin dialog");
  await page.getByRole("dialog").getByRole("button", { name: "Make an admin" }).click();
  await expect(page.getByText("They're an administrator now")).toBeVisible();
  await gate(page, "admin person made admin");
  await page.getByRole("button", { name: "Remove as admin" }).click();
  await expect(page.getByRole("dialog")).toBeVisible();
  await gate(page, "admin person remove admin dialog");
  await page.getByRole("dialog").getByRole("button", { name: "Remove as admin" }).click();
  await expect(page.getByText("They're no longer an administrator")).toBeVisible();

  // Starting Sam's change of email for him, as if his old inbox were gone. His own
  // change below replaces it.
  await expect(page.getByRole("heading", { name: "Change their email" })).toBeVisible();
  await page.getByLabel("Their new email").fill("not an address");
  await page.getByRole("button", { name: "Email them a link" }).click();
  await expect(page.getByText("Enter an email address like name@example.org.")).toBeVisible();
  await gate(page, "admin person start email error");
  await page.getByLabel("Their new email").fill("sam.phone@example.org");
  await page.getByRole("button", { name: "Email them a link" }).click();
  await expect(page.getByText("Nothing changes until they open the link")).toBeVisible();
  await gate(page, "admin person start email sent");
  await page.goto("/admin/people?q=pat%40cloverdale.example");
  await page.locator("#main").getByRole("link", { name: "Pat Admin" }).click();
  await expect(page.getByText("You're the only administrator, so you can't stop being one.")).toBeVisible();
  await gate(page, "admin person last admin");

  await page.goto("/admin/settings");
  await expect(page.getByRole("heading", { name: "Your church" })).toBeVisible();
  await gate(page, "admin settings church");
  await page.getByLabel("Office email").fill("not an address");
  await page.getByRole("region", { name: "Your church" }).getByRole("button", { name: "Save" }).click();
  await expect(page.getByText("Check these, then try again")).toBeVisible();
  await gate(page, "admin settings church errors");
  await page.getByLabel("Office email").fill("office@cloverdale.example");
  await page.getByRole("region", { name: "Your church" }).getByRole("button", { name: "Save" }).click();
  await expect(page.getByText("Saved.")).toBeVisible();
  await expect(page.getByLabel("Office email")).toHaveValue("office@cloverdale.example");
  await gate(page, "admin settings church saved");

  // Sam changes his email: each step's page, and the profile as it waits.
  const samPage = await (await browser.newContext()).newPage();
  await watchCSP(samPage);
  const signin = await signIn(samPage, sam);
  await samPage.goto("/profile");
  await expect(samPage.getByRole("heading", { name: "Change your email" })).toBeVisible();
  await gate(samPage, "profile email change");
  await samPage.getByLabel("New email").fill("not an address");
  await samPage.getByRole("button", { name: "Change my email" }).click();
  await expect(samPage.getByText("Enter an email address like name@example.org.")).toBeVisible();
  await gate(samPage, "profile email change error");
  await samPage.getByLabel("New email").fill(samNew);
  await samPage.getByRole("button", { name: "Change my email" }).click();
  await expect(samPage.getByText("Waiting for you to confirm", { exact: true })).toBeVisible();
  await gate(samPage, "profile email waiting");

  const elsewhere = await (await browser.newContext()).newPage();
  await watchCSP(elsewhere);
  const confirm = await latestLink(page, sam, "l", signin);
  await elsewhere.goto(confirm);
  await expect(elsewhere.getByRole("heading", { name: "Confirm you want to change your email" })).toBeVisible();
  await gate(elsewhere, "email change current link");
  await elsewhere.getByRole("button", { name: "Yes, change my email" }).click();
  await expect(elsewhere.getByRole("heading", { name: "Check your new inbox" })).toBeVisible();
  await gate(elsewhere, "email change sent");

  await samPage.goto("/profile");
  await expect(samPage.getByText(`Waiting for you to confirm ${samNew}`)).toBeVisible();
  await gate(samPage, "profile email waiting new");
  await samPage.getByRole("button", { name: "Cancel the change" }).click();
  await expect(samPage.getByRole("dialog")).toBeVisible();
  await gate(samPage, "profile email cancel dialog");
  await samPage.getByRole("dialog").getByRole("button", { name: "Keep waiting" }).click();

  // The new address's link, in his own browser: a page with a button.
  await samPage.goto(await latestLink(page, samNew));
  await expect(samPage.getByRole("heading", { name: "Confirm your new email" })).toBeVisible();
  await gate(samPage, "email change new link");
  await samPage.getByRole("button", { name: "Confirm my new email" }).click();
  await expect(samPage.getByText("You sign in with this address now")).toBeVisible();
  await expect(samPage.getByText(samNew, { exact: true })).toBeVisible();
  await gate(samPage, "profile email changed");

  await elsewhere.goto(await latestLink(page, sam, "l", confirm));
  await expect(elsewhere.getByRole("heading", { name: "Undo the change to your email?" })).toBeVisible();
  await gate(elsewhere, "email change undo link");
  await elsewhere.getByRole("button", { name: "Undo the change" }).click();
  await expect(elsewhere.getByRole("heading", { name: "Your email is back as it was" })).toBeVisible();
  await gate(elsewhere, "email change undone");
  await samPage.goto("/profile");
  await expect(samPage).toHaveURL(/\/signin$/);
});
