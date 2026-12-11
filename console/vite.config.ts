import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// The dev server proxies the Lumen REST API so the console and coordinator can
// run side by side during development. LUMEN_API overrides the target; the
// default matches the Docker Compose mapping (18080).
const target = process.env.LUMEN_API ?? "http://127.0.0.1:18080";

export default defineConfig({
  plugins: [react()],
  server: {
    host: "127.0.0.1",
    port: 5173,
    strictPort: true,
    proxy: {
      "/v1": { target, changeOrigin: true },
    },
  },
  preview: {
    port: 4173,
  },
  build: {
    outDir: "dist",
    sourcemap: true,
  },
});
