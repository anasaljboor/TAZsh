import { defineConfig } from "vitest/config";
import { svelte } from "@sveltejs/vite-plugin-svelte";

export default defineConfig(({ mode }) => ({
  // make gui-dev points the app at this address (FRONTEND_DEVSERVER_URL); loopback only.
  server: { host: "127.0.0.1", port: 9245, strictPort: true },
  preview: { host: "127.0.0.1", port: 9246, strictPort: true },
  plugins: [svelte()],
  // Component tests mount Svelte in jsdom: the browser build of Svelte, not the server one.
  resolve: mode === "test" ? { conditions: ["browser"] } : undefined,
  test: { include: ["src/**/*.test.ts"] },
}));
