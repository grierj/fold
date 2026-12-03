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
