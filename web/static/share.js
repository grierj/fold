// The date page's Share: the device's share sheet where there is one, else
// copying the link. Without this script the link is in a field to select and
// copy.
(() => {
  const actions = document.getElementById("share-actions");
  const field = document.getElementById("share-link");
  const button = document.getElementById("share-copy");
  const status = document.getElementById("share-status");
  const fallback = document.getElementById("share-field");
  if (!actions || !field || !button || !status || !fallback) return;
  const sheet = typeof navigator.share === "function";
  if (!sheet && !(navigator.clipboard && navigator.clipboard.writeText)) return;
  button.textContent = sheet ? "Share" : "Copy link";
  fallback.hidden = true;
  actions.hidden = false;
  field.addEventListener("focus", () => field.select());
  button.addEventListener("click", async () => {
    status.textContent = "";
    try {
      if (sheet) {
        await navigator.share({ title: document.title, url: field.value });
        return;
      }
      await navigator.clipboard.writeText(field.value);
      status.textContent = "Link copied.";
    } catch (err) {
      if (sheet && err?.name === "AbortError") return;
      // A failed share should leave the link ready for manual copying.
      fallback.hidden = false;
      field.focus();
      field.select();
    }
  });
})();
