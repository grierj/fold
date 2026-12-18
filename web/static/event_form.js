// Keeps monthly repeat week choices matched to the chosen start date so
// leaders do not have to calculate which week of the month a date falls on.
(() => {
  const dateInput = document.getElementById("date");
  const radios = Array.from(document.querySelectorAll('input[name="month_week"]'));
  if (!(dateInput instanceof HTMLInputElement) || radios.length === 0) return;

  const validWeeks = (val) => {
    const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(val);
    if (!m) return null;
    const y = Number(m[1]), mo = Number(m[2]) - 1, d = Number(m[3]);
    const dt = new Date(Date.UTC(y, mo, d));
    if (dt.getUTCFullYear() !== y || dt.getUTCMonth() !== mo || dt.getUTCDate() !== d) return null;
    const out = [];
    const nth = Math.floor((d - 1) / 7) + 1;
    if (nth <= 4) out.push(String(nth));
    const next = new Date(Date.UTC(y, mo, d + 7));
    if (next.getUTCMonth() !== mo) out.push("-1");
    return out;
  };

  const sync = () => {
    const allowed = validWeeks(dateInput.value);
    if (!allowed) return;
    let checkedValid = false;
    for (const r of radios) {
      const ok = allowed.includes(r.value);
      r.disabled = !ok;
      if (ok && r.checked) checkedValid = true;
    }
    if (!checkedValid) {
      const first = radios.find((r) => allowed.includes(r.value));
      if (first) first.checked = true;
    }
  };

  dateInput.addEventListener("input", sync);
  dateInput.addEventListener("change", sync);
  sync();
})();

// Read the same choices the leader sees, including settings inside More options.
// Dates here are calendar days in the event's zone, regardless of the device.
(() => {
  const byID = (id) => document.getElementById(id);
  const review = byID("schedule-review");
  const form = review.closest("form");
  const selected = (name) => form.querySelector(`input[name="${name}"]:checked`);
  const formatDay = (field, options) =>
    field.valueAsDate?.toLocaleDateString("en-US", { ...options, timeZone: "UTC" });

  const schedule = () => {
    const date = byID("date");
    const start = formatDay(date, { weekday: "short", month: "short", day: "numeric", year: "numeric" });
    const repeat = selected("repeat");
    if (!start || !repeat) return "Choose a start date and repeat option";
    let pattern = repeat.labels[0].textContent.trim();
    if (repeat.value === "once") return `${pattern} · ${start}`;
    if (repeat.value === "monthly") {
      const week = selected("month_week")?.labels[0].textContent.trim();
      if (week) pattern = `${week} ${formatDay(date, { weekday: "long" })} of each month`;
    }
    const until = byID("until");
    if (until.validity.badInput || (until.valueAsDate && until.valueAsDate < date.valueAsDate)) {
      return "Check the last date";
    }
    const end = formatDay(until, { month: "short", day: "numeric", year: "numeric" });
    return `${pattern} · From ${start} · ${end ? "Through " + end : "No end date"}`;
  };

  const update = () => {
    const audience = selected("visibility");
    byID("review-audience").textContent = audience?.labels[0].querySelector(".choice-hint")?.textContent || "Choose who can see it";
    byID("review-repeat").textContent = schedule();
    const time = byID("time").valueAsDate?.toLocaleTimeString("en-US", {
      hour: "numeric", minute: "2-digit", timeZone: "UTC",
    });
    byID("review-time").textContent = time ? `${time} (${review.dataset.zone} time)` : "Choose a start time";
    const seats = byID("seats");
    const location = byID("location");
    let limit = "No limit";
    if (location) {
      const room = location.value.startsWith("room-") || location.value === "keep";
      byID("offsite-place").hidden = location.value !== "offsite";
      byID("room-times").hidden = !room;
      byID("room-detail").textContent = room ? location.selectedOptions[0].textContent : "";
      if (room) limit = "Room capacity, then a waitlist";
    }
    if (seats.validity.badInput || seats.value) {
      const n = seats.valueAsNumber;
      limit = /^\d+$/.test(seats.value) && n >= 1 && n <= Number(review.dataset.maxSeats)
        ? `${n} per date, then a waitlist` : "Check the seat limit";
    }
    byID("review-seats").textContent = limit;
    const amount = byID("fee").value.trim();
    const note = byID("fee_note").value.trim();
    const dollars = Number(amount.replace(/^\$/, ""));
    const valid = /^\$?\d*(\.\d{1,2})?$/.test(amount) && dollars > 0 && dollars <= 10000;
    byID("review-fee").textContent = valid
      ? "$" + dollars.toFixed(Number.isInteger(dollars) ? 0 : 2) + (note ? " — " + note : "")
      : amount || note ? "Check the fee amount" : "Free";
    byID("review-remind").textContent = byID("remind").selectedOptions[0].textContent;
    review.hidden = false;
  };
  form.addEventListener("input", update);
  form.addEventListener("change", update);
  window.addEventListener("pageshow", update);
  update();
})();
