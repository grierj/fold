// A reload of a form response can repeat the submission.
document.getElementById("automatic").hidden = false;
const destination = document.querySelector("[data-return-home]") ? "/" : location.href;

async function checkSite() {
  try {
    const response = await fetch("/healthz", { cache: "no-store" });
    if (response.ok) {
      location.replace(destination);
      return;
    }
  } catch {
    // A restart can briefly interrupt the connection.
  }
  setTimeout(checkSite, 3000);
}

setTimeout(checkSite, 3000);
