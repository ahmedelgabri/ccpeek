import { test, expect } from "@playwright/test";
import { execFileSync, spawn, type ChildProcess } from "node:child_process";
import { appendFileSync, cpSync, mkdtempSync, rmSync } from "node:fs";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";

// The live tail needs a watching server and a source file it may append
// to, so this spec runs its own server over a COPY of the fixtures: the
// shared server and fixtures stay untouched.

const SESSION = "11111111-aaaa-bbbb-cccc-111111111111";

function freePort(): Promise<number> {
  return new Promise((resolve, reject) => {
    const srv = createServer();
    srv.once("error", reject);
    srv.listen(0, "127.0.0.1", () => {
      const address = srv.address();
      const port = typeof address === "object" && address ? address.port : 0;
      srv.close(() => resolve(port));
    });
  });
}

async function waitReady(origin: string, server: ChildProcess) {
  const deadline = Date.now() + 120_000;
  while (Date.now() < deadline) {
    if (server.exitCode !== null)
      throw new Error(`server exited with ${server.exitCode}`);
    try {
      const res = await fetch(`${origin}/api/v1/ready`);
      if (res.ok) return;
    } catch {
      // not listening yet
    }
    await new Promise((r) => setTimeout(r, 250));
  }
  throw new Error("live server never became ready");
}

test("open transcripts and workflows show appended evidence without a reload", async ({
  page,
}) => {
  test.setTimeout(180_000);
  const dir = mkdtempSync(join(tmpdir(), "ccpeek-live-"));
  const fixtures = join(dir, "testdata");
  cpSync("testdata", fixtures, { recursive: true });
  // A built binary, not `go run`: killing `go run` can leave the compiled
  // server it started running.
  const bin = join(dir, "ccpeek");
  execFileSync("go", ["build", "-tags", "withui", "-o", bin, "./cmd/ccpeek"]);
  const port = await freePort();
  const origin = `http://127.0.0.1:${port}`;
  const server = spawn(
    bin,
    [
      "--claude-dir",
      fixtures,
      "--port",
      String(port),
      "--index-file",
      join(dir, "ccpeek2.db"),
      "--data-file",
      join(dir, "ccpeek.db"),
      "--watch",
    ],
    {
      env: {
        ...process.env,
        PI_CODING_AGENT_DIR: join(fixtures, "agents/pi"),
        CODEX_HOME: join(fixtures, "agents/codex"),
        OPENCODE_DATA_DIR: join(fixtures, "agents/opencode"),
        CCPEEK_CURSOR_DIR: join(fixtures, "agents/cursor"),
        CCPEEK_NO_PRICING_REFRESH: "1",
      },
      stdio: "ignore",
    },
  );
  try {
    await waitReady(origin, server);

    let navigations = 0;
    page.on("request", (request) => {
      if (request.isNavigationRequest() && request.frame() === page.mainFrame())
        navigations++;
    });
    await page.goto(`${origin}/sessions/claude-code/${SESSION}`);
    await expect(
      page.getByText("Done, this looks solid. Thanks!"),
    ).toBeVisible();

    // From here on, only the changed suffix may be fetched: a refetch
    // from seq 0 would mean the whole transcript was reloaded.
    const transcriptStarts: number[] = [];
    page.on("request", (request) => {
      const url = new URL(request.url());
      if (url.pathname.endsWith(`/${SESSION}/transcript`))
        transcriptStarts.push(Number(url.searchParams.get("from_seq") ?? 0));
    });

    appendFileSync(
      join(fixtures, "projects/test-project", `${SESSION}.jsonl`),
      JSON.stringify({
        type: "user",
        timestamp: "2025-06-10T09:18:00Z",
        uuid: "u-live-1",
        message: { role: "user", content: "A live line from the e2e test" },
        sessionId: SESSION,
        cwd: "/tmp/test-project",
        gitBranch: "feat/jwt-auth",
      }) + "\n",
    );

    await expect(page.getByText("A live line from the e2e test")).toBeVisible({
      timeout: 30_000,
    });
    expect(navigations).toBe(1);
    expect(transcriptStarts.length).toBeGreaterThan(0);
    expect(Math.min(...transcriptStarts)).toBeGreaterThan(0);

    // Workflow-only writes also publish a parent-session change. The
    // selected run, attempt summary and journal must all catch up.
    const workflowSession = "44444444-aaaa-bbbb-cccc-444444444444";
    await page.goto(
      `${origin}/sessions/claude-code/${workflowSession}?tab=workflows&run=wf_e2edemo01&attempt=a0e2e000000003`,
    );
    await expect(page.getByText("attempt a0e2e000000003")).toBeVisible();
    const attempt = page.getByRole("button", { name: /a0e2e000000003/ });
    await expect(attempt).toContainText("started, no result recorded");
    appendFileSync(
      join(fixtures, "projects/-Users-demo-code-web-app", workflowSession,
        "subagents/workflows/wf_e2edemo01/journal.jsonl"),
      JSON.stringify({
        type: "result", key: "check:live", agentId: "a0e2e000000003",
        result: { summary: "completed after the inspector opened" },
      }) + "\n",
    );
    await expect(page.getByText("check:live", { exact: true })).toBeVisible({
      timeout: 30_000,
    });
    await expect(attempt).toContainText("result recorded");
    await expect(attempt).not.toContainText("no result recorded");
    await expect(page).toHaveURL(/run=wf_e2edemo01&attempt=a0e2e000000003/);
    expect(navigations).toBe(2);
  } finally {
    server.kill("SIGTERM");
    rmSync(dir, { recursive: true, force: true });
  }
});
