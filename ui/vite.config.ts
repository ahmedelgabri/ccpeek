import { fileURLToPath } from "node:url";
import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

// The SPA builds into internal/webui/dist and ships inside the Go binary
// via go:embed — distribution stays a single binary.
// In dev, Vite proxies /api to a running `ccpeek` server.
export default defineConfig({
  plugins: [react(), tailwindcss()],
  base: "/",
  resolve: {
    // Only @pierre/diffs' unused Shiki backends reach these; see the stub.
    alias: [
      /^shiki(?:\/.*)?$/,
      /^@pierre\/theming\/themes$/,
      /^@pierre\/highlights\/themes\/loader$/,
    ].map((find) => ({
      find,
      replacement: fileURLToPath(
        new URL("./src/diffs-stubs.ts", import.meta.url),
      ),
    })),
  },
  build: {
    outDir: "../internal/webui/dist",
    emptyOutDir: true,
  },
  server: {
    proxy: {
      // Keep the browser-facing Host aligned with Origin. The API rejects
      // mutations from any other origin, including other loopback ports.
      "/api": { target: "http://localhost:3000", changeOrigin: false },
    },
  },
});
