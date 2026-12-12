import { expect } from "@playwright/test";
import { test } from "./fixtures";
import { cspViolations } from "./gates";

test.use({ site: "admin" });

test("a confirmation dialog works without native commands", async ({ adminPage: page }) => {
  await page.addInitScript(() => {
    Reflect.deleteProperty(HTMLButtonElement.prototype, "commandForElement");
    // Removing the JS property alone leaves native click behavior in newer engines.
    document.addEventListener("click", (event) => {
      if (event.target instanceof Element && event.target.closest("button[commandfor]")) {
        event.preventDefault();
      }
    }, true);
  });
  await page.goto("/admin/gallery");
  await page.getByRole("button", { name: "Delete this" }).click();
  const dialog = page.getByRole("dialog", { name: "Delete this group?" });
  await expect(dialog).toBeVisible();
  await dialog.getByRole("button", { name: "Keep it" }).click();
  await expect(dialog).toBeHidden();
  expect(await cspViolations(page)).toEqual([]);
});
