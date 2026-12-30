import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";
import { ensureCore, resolveCoreTarget, stopCore } from "./ensure-core.mjs";

const coreTarget = resolveCoreTarget();
const wsTarget = coreTarget.replace(/^http/, "ws");

export default defineConfig({
  plugins: [
    react(),
    {
      name: "ensure-core",
      async configureServer(server) {
        // go run may still be compiling when the developer quits Vite.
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
        await ensureCore();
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
