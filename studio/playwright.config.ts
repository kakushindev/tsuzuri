import { defineConfig } from "@playwright/test";

export default defineConfig({
  testDir: "tests",
  workers: 1,
  use: {
    baseURL: process.env.BASE_URL ?? "http://127.0.0.1:8080",
    // Chromium by default; release runs also use firefox and webkit.
    browserName: (process.env.STUDIO_BROWSER ?? "chromium") as "chromium" | "firefox" | "webkit",
    trace: "retain-on-failure",
    // Motion is decorative and every animation honors reduced motion; tests
    // run without it so clicks never wait for transitions to settle.
    reducedMotion: "reduce",
    // Firefox on macOS only tabs to form controls unless told otherwise.
    ...(process.env.STUDIO_BROWSER === "firefox" ? { launchOptions: { firefoxUserPrefs: { "accessibility.tabfocus": 7 } } } : {}),
  },
});
