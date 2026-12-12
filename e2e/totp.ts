import { expect, type Page } from "@playwright/test";
import { createHmac } from "node:crypto";

const secrets: Record<string, { secret: string; last: number }> = {};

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
  secrets[email] = { secret, last: 0 };
}

// nextCode is the admin's next code, waiting for the clock when the step
// after the last used is still too far ahead.
export async function nextCode(email: string): Promise<string> {
  const kept = secrets[email];
  expect(kept, `an authenticator app for ${email}`).toBeTruthy();
  const step = Math.max(stepNow(), kept.last + 1);
  while (step > stepNow() + 1) await new Promise((r) => setTimeout(r, 1000));
  secrets[email] = { ...kept, last: step };
  return code(kept.secret, step);
}

export function wrongCode(email: string): string {
  const { secret } = secrets[email];
  const near = [-1, 0, 1, 2].map((d) => code(secret, stepNow() + d));
  return ["000000", "111111", "222222", "333333", "444444"].find((c) => !near.includes(c))!;
}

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
