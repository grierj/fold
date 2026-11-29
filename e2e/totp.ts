import { expect, type Page } from "@playwright/test";
import { createHmac } from "node:crypto";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

// The admins' authenticator apps in the gates: each admin's secret, read from
// the setup page as a person would type it into an app, and the codes an
// app would show (RFC 6238). Spec files may run in fresh workers, so the
// secrets, and the newest step each was used for, live in a file in the
// site's data folder. A code works once, so the next one is for the step
// after the last used, which the server allows for a phone's clock drift.

type Kept = Record<string, { secret: string; last: number }>;

const file = () => join(process.env.E2E_DATA_DIR!, "e2e-second-factors.json");
const load = (): Kept => (existsSync(file()) ? JSON.parse(readFileSync(file(), "utf8")) : {});
const save = (k: Kept) => writeFileSync(file(), JSON.stringify(k));

function base32(text: string): Buffer {
  const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";
  let bits = "";
  for (const c of text.replace(/\s/g, "")) bits += alphabet.indexOf(c).toString(2).padStart(5, "0");
  const out = [];
  for (let i = 0; i + 8 <= bits.length; i += 8) out.push(parseInt(bits.slice(i, i + 8), 2));
  return Buffer.from(out);
}

export function code(secret: string, step: number): string {
  const msg = Buffer.alloc(8);
  msg.writeBigUInt64BE(BigInt(step));
  const sum = createHmac("sha1", base32(secret)).update(msg).digest();
  const off = sum[sum.length - 1] & 0x0f;
  return ((sum.readUInt32BE(off) & 0x7fffffff) % 1_000_000).toString().padStart(6, "0");
}

const stepNow = () => Math.floor(Date.now() / 30_000);

export function keepSecret(email: string, secret: string) {
  const k = load();
  k[email] = { secret, last: 0 };
  save(k);
}

// nextCode is the admin's next code, waiting for the clock when the step
// after the last used is still too far ahead.
export async function nextCode(email: string): Promise<string> {
  const k = load();
  const kept = k[email];
  expect(kept, `an authenticator app for ${email}`).toBeTruthy();
  const step = Math.max(stepNow(), kept.last + 1);
  while (step > stepNow() + 1) await new Promise((r) => setTimeout(r, 1000));
  k[email] = { ...kept, last: step };
  save(k);
  return code(kept.secret, step);
}

// wrongCode is six digits no step near now makes.
export function wrongCode(email: string): string {
  const { secret } = load()[email];
  const near = [-1, 0, 1, 2].map((d) => code(secret, stepNow() + d));
  return ["000000", "111111", "222222", "333333", "444444"].find((c) => !near.includes(c))!;
}

// giveCode enters the admin's next code on the page that asks for it.
export async function giveCode(page: Page, email: string) {
  await page.getByLabel("Code", { exact: true }).fill(await nextCode(email));
  await page.getByRole("button", { name: "Continue" }).click();
}

// setUp sets up the admin's authenticator app from the setup page in front of
// it, keeps the secret, and returns the page of recovery codes.
export async function setUp(page: Page, email: string) {
  await page.getByRole("button", { name: "Set it up" }).click();
  const secret = await page.locator("#secret").innerText();
  keepSecret(email, secret);
  await page.getByLabel("Code from the app").fill(await nextCode(email));
  await page.getByRole("button", { name: "Turn it on" }).click();
  await expect(page.getByRole("heading", { name: "Your recovery codes" })).toBeVisible();
}
