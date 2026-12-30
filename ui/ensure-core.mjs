import { spawn } from "node:child_process";
import { existsSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";

globalThis.__ainterviewCore ??= { child: null };
const state = globalThis.__ainterviewCore;

export function resolveCoreTarget() {
  return (
    process.env.CORE_TARGET ??
    `http://${process.env.CORE_ADDR ?? "127.0.0.1:8787"}`
  );
}

function healthUrl() {
  return `${resolveCoreTarget().replace(/\/$/, "")}/healthz`;
}

async function healthy(timeoutMs = 800) {
  try {
    const res = await fetch(healthUrl(), {
      signal: AbortSignal.timeout(timeoutMs),
    });
    return res.ok;
  } catch {
    return false;
  }
}

export async function ensureCore() {
  if (await healthy()) {
    console.log("[ensure-core] Core already running");
    return state.child;
  }
  const uiDir = dirname(fileURLToPath(import.meta.url));
  const coreDir = resolve(uiDir, "../core");
  const bin = process.env.CORE_BIN;
  let command;
  let args;
  if (bin) {
    if (!existsSync(bin)) {
      console.warn(`[ensure-core] CORE_BIN not found: ${bin}`);
    }
    command = bin;
    args = [];
  } else {
    command = process.env.GO_BIN ?? "go";
    args = ["run", "./cmd/core"];
  }
  const child = spawn(command, args, {
    cwd: coreDir,
    env: process.env,
    detached: process.platform !== "win32",
    stdio: "inherit",
  });
  state.child = child;
  child.on("exit", () => {
    if (state.child === child) {
      state.child = null;
    }
  });
  const deadline = Date.now() + 15000;
  while (Date.now() < deadline) {
    if (await healthy()) {
      console.log("[ensure-core] Core started");
      return child;
    }
    await new Promise((resolve) => setTimeout(resolve, 250));
  }
  console.warn("[ensure-core] Core did not become healthy within 15s");
  return child;
}

export function stopCore() {
  const child = state.child;
  state.child = null;
  if (!child) {
    return;
  }
  try {
    if (process.platform !== "win32" && child.pid) {
      process.kill(-child.pid, "SIGTERM");
    } else {
      child.kill("SIGTERM");
    }
  } catch {
    // Process may have already exited.
  }
}
