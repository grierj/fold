import { defineConfig } from "@playwright/test";

process.env.TZ = "America/Boise";

export default defineConfig({
  testDir: ".",
  testMatch: /.*\.spec\.ts/,
  workers: 3,
  fullyParallel: true,
  timeout: 120_000,
  reporter: [["list"]],
  use: {
    timezoneId: process.env.TZ,
    launchOptions: process.env.CHROMIUM_PATH ? { executablePath: process.env.CHROMIUM_PATH } : {},
  },
});
