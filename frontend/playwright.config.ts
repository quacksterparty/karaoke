import { defineConfig } from "@playwright/test";

const baseURL = "http://127.0.0.1:38094";
const executablePath = process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE;

export default defineConfig({
  testDir: "./e2e",
  timeout: 45_000,
  // One fake party store serves the whole run: a second worker would race the
  // single active party between tests, so the suite is serial.
  workers: 1,
  use: {
    baseURL,
    browserName: "chromium",
    viewport: { width: 390, height: 740 },
    reducedMotion: "reduce",
    launchOptions: executablePath ? { executablePath } : {},
    screenshot: "only-on-failure",
  },
  webServer: {
    command: "node e2e/server.ts",
    url: `${baseURL}/host`,
    env: { PUBLIC_URL: baseURL },
    gracefulShutdown: { signal: "SIGTERM", timeout: 10_000 },
    reuseExistingServer: false,
  },
});
