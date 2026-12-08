import { defineConfig, type Plugin } from "vitest/config";
import { svelte } from "@sveltejs/vite-plugin-svelte";

// The WebView's Content Security Policy (spec 008, Part 6): everything from the bundle, nothing remote,
// no frames, no eval. Built pages only: the dev server needs its inline HMR client.
export const csp = [
  "default-src 'self'",
  "script-src 'self'",
  "style-src 'self'",
  // xterm.js writes <style> elements for cell size, cursor and colours (no nonce option). Style attributes stay
  // blocked, and nothing can be fetched from elsewhere. Owner decision: docs/decisions/2026-12-08-csp-style-elements.md.
  "style-src-elem 'self' 'unsafe-inline'",
  "font-src 'self'",
  "img-src 'self'",
  "connect-src 'self'",
  "frame-src 'none'",
  "child-src 'none'",
  "worker-src 'none'",
  "object-src 'none'",
  "base-uri 'none'",
  "form-action 'none'",
].join("; ");

const policy: Plugin = {
  name: "tazsh-csp",
  apply: "build",
  transformIndexHtml: () => [{ tag: "meta", attrs: { "http-equiv": "Content-Security-Policy", content: csp }, injectTo: "head-prepend" }],
};

export default defineConfig(({ mode }) => ({
  // make gui-dev points the app at this address (FRONTEND_DEVSERVER_URL); loopback only.
  server: { host: "127.0.0.1", port: 9245, strictPort: true },
  preview: { host: "127.0.0.1", port: 9246, strictPort: true },
  plugins: [svelte(), policy],
  build: { assetsInlineLimit: 0 }, // fonts and images as files: the policy allows no data: URLs
  // Component tests mount Svelte in jsdom: the browser build of Svelte, not the server one.
  resolve: mode === "test" ? { conditions: ["browser"] } : undefined,
  test: { include: ["src/**/*.test.ts"] },
}));
