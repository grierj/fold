import { expect, test } from "@playwright/test";
import { cspViolations, watchCSP } from "./gates";

// Verifies that dialog.js opens and closes <dialog> controls even in browsers
// that lack the Invoker Commands API (commandfor/command, e.g. Safari < 26.2).
test("dialog fallback works when commandForElement is unavailable", async ({ page }) => {
  await page.addInitScript(() => {
    delete (HTMLButtonElement.prototype as any).commandForElement;
  });
  await watchCSP(page);
  await page.goto("/setup");
  // Inject a minimal dialog button pair matching partials/controls.html to
  // exercise dialog.js directly under the real strict CSP header.
  await page.evaluate(() => {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.textContent = "Open fallback dialog";
    btn.setAttribute("commandfor", "compat-dlg");
    btn.setAttribute("command", "show-modal");
    const dlg = document.createElement("dialog");
    dlg.id = "compat-dlg";
    const closeBtn = document.createElement("button");
    closeBtn.type = "button";
    closeBtn.textContent = "Close fallback dialog";
    closeBtn.setAttribute("commandfor", "compat-dlg");
    closeBtn.setAttribute("command", "close");
    dlg.appendChild(closeBtn);
    document.body.append(btn, dlg);
  });
  await page.getByRole("button", { name: "Open fallback dialog" }).click();
  await expect(page.locator("#compat-dlg")).toHaveAttribute("open", "");
  await page.getByRole("button", { name: "Close fallback dialog" }).click();
  await expect(page.locator("#compat-dlg")).not.toHaveAttribute("open", "");
  expect(await cspViolations(page)).toEqual([]);
});
