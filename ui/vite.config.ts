import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";
import { ensureCore, stopCore } from "./ensure-core.mjs";

const coreTarget = process.env.CORE_TARGET ?? "http://127.0.0.1:8787";
const wsTarget = coreTarget.replace(/^http/, "ws");

export default defineConfig({
  plugins: [
    react(),
    {
      name: "ensure-core",
      async configureServer(server) {
        await ensureCore();
        server.httpServer?.once("close", () => stopCore());
        process.once("exit", () => stopCore());
        process.once("SIGINT", () => {
          stopCore();
          process.exit(0);
        });
        process.once("SIGTERM", () => {
          stopCore();
          process.exit(0);
        });
      },
    },
  ],
  server: {
    port: 5173,
    proxy: {
      "/healthz": {
        target: coreTarget,
        changeOrigin: true,
      },
      "/config": {
        target: coreTarget,
        changeOrigin: true,
      },
      "/practice-configs": {
        target: coreTarget,
        changeOrigin: true,
      },
      "/score": {
        target: coreTarget,
        changeOrigin: true,
      },
      "/sessions": {
        target: coreTarget,
        changeOrigin: true,
      },
      "/ws": {
        target: wsTarget,
        ws: true,
      },
    },
  },
});
