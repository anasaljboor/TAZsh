import { defineConfig } from "vitest/config";
import { svelte } from "@sveltejs/vite-plugin-svelte";

export default defineConfig({
  // make gui-dev points the app at this address (FRONTEND_DEVSERVER_URL); loopback only.
  server: { host: "127.0.0.1", port: 9245, strictPort: true },
  preview: { host: "127.0.0.1", port: 9246, strictPort: true },
  plugins: [svelte()],
  test: { include: ["src/**/*.test.ts"] },
});
