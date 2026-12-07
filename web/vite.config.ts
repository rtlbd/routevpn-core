import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import { fileURLToPath, URL } from "node:url";

// The app is served from the API's origin (ADR-0029). In development the
// Vite server proxies /api to the compose stack's Nginx.
export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: { alias: { "@": fileURLToPath(new URL("./src", import.meta.url)) } },
  server: {
    port: 5173,
    proxy: { "/api": { target: process.env.ROUTEVPN_API ?? "http://127.0.0.1:8080", changeOrigin: false } },
  },
  build: { target: "es2022", sourcemap: false, chunkSizeWarningLimit: 400 },
  test: { environment: "jsdom", include: ["src/**/*.test.{ts,tsx}"] },
});
