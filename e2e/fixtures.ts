import { expect, test as base, type Page } from "@playwright/test";
import { execFileSync, spawn } from "node:child_process";
import { once } from "node:events";
import { randomBytes } from "node:crypto";
import { mkdtempSync, rmSync } from "node:fs";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { watchCSP } from "./gates";
import { signIn } from "./session";
import { setUp } from "./totp";

type Site = "empty" | "admin" | "group" | "import" | "members" | "roster" | "audit" | "mail";
const pat = "pat@cloverdale.example";

// Seed only a stopped, migrated site. Authentication always goes through the UI.
function seed(dir: string, site: Site) {
  const db = new DatabaseSync(join(dir, "app.db"));
  try {
    db.exec("PRAGMA foreign_keys = ON");
    const setting = db.prepare("INSERT OR REPLACE INTO settings VALUES (?, ?, unixepoch())");
    setting.run("setup.done", "1");
    setting.run("church.name", "Cloverdale Church of God");
    setting.run("church.zone", "America/Boise");
    setting.run("church.office_email", "office@cloverdale.example");
    setting.run("mail.provider", "outbox");
    setting.run("mail.from", "office@cloverdale.example");
    if (site !== "mail") {
      setting.run("church.address", "1234 W Main St, Boise, ID 83702");
      setting.run("mail.reply_to", "office@cloverdale.example");
    }

    const add = db.prepare(`INSERT INTO people
      (uid, name, email, status, is_admin, admin_since, created_at, updated_at)
      VALUES (?, ?, ?, ?, ?, CASE WHEN ? THEN unixepoch('now', '-31 days') END, unixepoch('now', '-31 days'), unixepoch())`);
    function person(name: string, email: string, status = "active", admin = false) {
      const uid = Array.from(randomBytes(26), n => "abcdefghijklmnopqrstuvwxyz234567"[n % 32]).join("");
      add.run(uid, name, email, status, Number(admin), Number(admin));
    }
    person("Pat Admin", pat, "active", true);
    if (site === "audit") {
      person("Ada Approver", "ada@example.org", "active", true);
      person("Ivy Admin", "ivy@example.org");
    }
    if (site === "import") {
      person("Ivy Admin", "ivy@example.org");
      person("Vera Visitor", "vera@example.org", "guest");
      person("Una Asker", "una@example.org", "pending");
    }
    if (site === "roster") {
      for (let i = 1; i <= 30; i++) person(`Member ${String(i).padStart(2, "0")}`, `member${i}@example.org`);
      db.exec(`INSERT INTO events (uid, title, visibility, zone, starts_local, minutes, repeat, created_at, updated_at)
          VALUES ('zyxwvutsrqponmlkjihgfedcba', 'Community lunch', 'church', 'UTC',
            strftime('%Y-%m-%dT%H:%M','now','-1 hour'), 180, 'once', unixepoch(), unixepoch());
        INSERT INTO dates (uid, event_id, day, starts_at, ends_at, starts_local)
          SELECT 'abcdefghijklmnopqrstuvwxyz', id, substr(starts_local,1,10), unixepoch(starts_local),
            unixepoch(starts_local,'+3 hours'), starts_local FROM events;
        INSERT INTO answers (date_id, person_id, status, created_at, updated_at)
          SELECT d.id, p.id, 'going', unixepoch(), unixepoch() FROM dates d CROSS JOIN people p WHERE p.is_admin = 0`);
    }
    if (site === "members") {
      person("Una Asker", "una@example.org");
      person("Noor Import", "noor@example.org");
    }
    if (["group", "import", "members"].includes(site)) {
      person("Sam Member", "sam@example.org");
      db.exec(`INSERT INTO groups (uid, name, visibility, status, created_at, updated_at)
          VALUES ('abcdefghijklmnopqrstuvwxyz', 'Tuesday Bible Study', 'invite_only', 'active', unixepoch(), unixepoch());
        INSERT INTO memberships (group_id, person_id, role, state, created_at, updated_at)
          SELECT g.id, p.id, CASE WHEN p.name = 'Noor Import' THEN 'member' ELSE 'leader' END,
                 'active', unixepoch(), unixepoch()
          FROM groups g CROSS JOIN people p WHERE p.name IN ('Pat Admin','Sam Member','Noor Import')`);
    }
  } finally {
    db.close();
  }
}

async function serve(dir: string, run: (url: string) => Promise<void>) {
  const socket = createServer().listen(0, "127.0.0.1");
  await once(socket, "listening");
  const address = socket.address();
  if (!address || typeof address === "string") throw new Error("No TCP port");
  const listen = `127.0.0.1:${address.port}`;
  const url = "http://" + listen;
  await new Promise<void>((resolve) => socket.close(() => resolve()));
  const server = spawn("../bin/fold", ["serve"], {
    env: {
      ...process.env, DEV: "1", DATA_DIR: dir, LISTEN: listen, SITE_URL: url,
      SECRET_KEY: "", SECRET_KEY_PREVIOUS: "", TRUSTED_PROXIES: "",
    },
    stdio: ["ignore", "ignore", "inherit"],
  });
  const exited = once(server, "exit");
  try {
    await Promise.race([
      expect.poll(async () => fetch(url + "/healthz").then(r => r.ok, () => false)).toBe(true),
      exited.then(() => { throw new Error("Fold exited during startup"); }),
    ]);
    await run(url);
  } finally {
    server.kill("SIGTERM");
    const [status] = await exited;
    expect(status, "Fold shutdown").toBe(0);
  }
}

export const test = base.extend<{ site: Site; dataDir: string; setupCode: string; adminPage: Page }>({
  site: ["empty", { option: true }],
  dataDir: async ({ site }, use) => {
    const dir = mkdtempSync(join(tmpdir(), "fold-e2e-"));
    try {
      if (site !== "empty") {
        await serve(dir, async () => {});
        seed(dir, site);
      }
      await use(dir);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  },
  baseURL: async ({ dataDir }, use) => serve(dataDir, use),
  setupCode: async ({ dataDir, baseURL }, use) => {
    const code = execFileSync("../bin/fold", ["setup-code"], {
      env: { ...process.env, DATA_DIR: dataDir, SITE_URL: baseURL },
    });
    await use(code.toString().trim());
  },
  adminPage: async ({ page }, use) => {
    await watchCSP(page);
    await signIn(page, pat);
    await page.goto("/admin/requests");
    await setUp(page, pat);
    await page.getByRole("link", { name: "I've saved them, continue" }).click();
    await use(page);
  },
});
