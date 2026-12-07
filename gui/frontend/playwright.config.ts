import { defineConfig } from "@playwright/test";

// The installed Chrome, not a downloaded browser: nothing is fetched beyond the npm registry (spec 008).
// The app's own engines (WebKit, WebKitGTK, WebView2) are checked by hand before merge.
export default defineConfig({
  testDir: "tests",
  use: { channel: "chrome", baseURL: "http://127.0.0.1:9246" },
  webServer: { command: "npx vite preview", url: "http://127.0.0.1:9246", reuseExistingServer: false },
});
