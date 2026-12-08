import { spawn } from "node:child_process";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

const origin = process.env.PUBLIC_URL;
if (!origin) throw new Error("Run the server through the Playwright config.");

const dataDir = await mkdtemp(join(tmpdir(), "quackster-e2e-"));
try {
  const env = {
    ...process.env,
    MA_URL: "",
    MA_TOKEN: "",
    MA_PLAYER_ID: "",
    HOST_SECRET: "browser-test",
    LISTEN_ADDR: new URL(origin).host,
    DATA_DIR: dataDir,
  };
  const server = spawn(
    fileURLToPath(new URL("../../quackster-karaoke", import.meta.url)),
    {
      env,
      stdio: "inherit",
    },
  );
  const stop = (): void => {
    server.kill("SIGTERM");
  };
  process.once("SIGTERM", stop);
  const code = await new Promise<number>((resolve, reject) => {
    server.once("error", reject);
    server.once("exit", (status) => resolve(status ?? 1));
  });
  process.removeListener("SIGTERM", stop);
  process.exitCode = code;
} finally {
  await rm(dataDir, { recursive: true, force: true });
}
