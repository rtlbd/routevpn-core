import { defineConfig, type Plugin } from "vitest/config";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import { fileURLToPath, URL } from "node:url";

// The dashboard's version: the release tag the image is built from
// (web/Dockerfile passes VERSION as ROUTEVPN_VERSION), "dev" otherwise.
const version = process.env.ROUTEVPN_VERSION?.trim() || "dev";

/**
 * Writes dist/version.json ({"version": ...}). Nginx serves it without
 * caching, so an open tab can tell that a newer dashboard is deployed.
 */
function versionFile(v: string): Plugin {
  return {
    name: "routevpn-version-file",
    apply: "build",
    generateBundle() {
      this.emitFile({ type: "asset", fileName: "version.json", source: `${JSON.stringify({ version: v })}\n` });
    },
  };
}

// The app is served from the API's origin (ADR-0029). In development the
// Vite server proxies /api to the compose stack's Nginx.
export default defineConfig({
  plugins: [react(), tailwindcss(), versionFile(version)],
  define: { __APP_VERSION__: JSON.stringify(version) },
  resolve: { alias: { "@": fileURLToPath(new URL("./src", import.meta.url)) } },
  server: {
    port: 5173,
    proxy: { "/api": { target: process.env.ROUTEVPN_API ?? "http://127.0.0.1:8080", changeOrigin: false } },
  },
  build: { target: "es2022", sourcemap: false, chunkSizeWarningLimit: 400 },
  test: { environment: "jsdom", include: ["src/**/*.test.{ts,tsx}"] },
});
