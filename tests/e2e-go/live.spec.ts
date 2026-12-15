import { test, expect } from "@playwright/test";
import { selectRecentDays } from "./timeline";
import { execFileSync, spawn, type ChildProcess } from "node:child_process";
import {
  appendFileSync,
  cpSync,
  mkdtempSync,
  mkdirSync,
  writeFileSync,
  rmSync,
} from "node:fs";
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

test("Scan keeps the selected finding beside a long page of results", async ({
  page,
}) => {
  await withArchive(
    async (origin) => {
      await page.setViewportSize({ width: 1366, height: 840 });
      await page.goto(origin + "/scan");
      const review = page.getByRole("region", { name: "Review findings" });
      const findings = review.getByRole("button", { name: /message · active/ });
      await expect(findings).toHaveCount(30);
      await findings.nth(18).click();
      expect(await page.evaluate(() => window.scrollY)).toBeGreaterThan(300);
      await expect(review.getByText("Redacted · 19 / 30")).toBeInViewport();
      await expect(
        review.getByRole("button", { name: "Ignore finding" }),
      ).toBeInViewport();
    },
    (fixtures) => {
      const messages = Array.from({ length: 30 }, (_, i) =>
        JSON.stringify({
          type: "user",
          sessionId: SESSION,
          uuid: "scan-" + i,
          timestamp: "2026-07-14T09:00:00Z",
          message: {
            role: "user",
            content:
              "fixture: ghp_" +
              "abcdefgh123456789".repeat(2) +
              String(i).padStart(2, "0"),
          },
        }),
      );
      appendFileSync(
        join(fixtures, "projects/test-project", SESSION + ".jsonl"),
        "\n" + messages.join("\n") + "\n",
      );
    },
  );
});

test("Insights selects a class and day before limiting occurrences", async ({
  page,
}) => {
  await withArchive(
    async (origin) => {
      await page.goto(origin + "/insights");
      const grid = page.getByRole("region", { name: "Errors per day" });
      await expect(
        grid.getByRole("button", { name: /server_error$/, pressed: true }),
      ).toBeVisible();
      await expect(
        grid.getByText("100 events · 1 session · 1 project"),
      ).toBeVisible();
      await grid.getByRole("button", { name: "Previous 14 days" }).click();
      await expect(
        grid.getByRole("button", { name: /server_error.*2026-09-30/ }),
      ).toBeEnabled();
      await grid.getByRole("button", { name: "Next 14 days" }).click();
      await expect(
        grid.getByTitle(/2026-10-05 · 0 events/).first(),
      ).toBeVisible();
      await page
        .getByRole("button", { name: /rate_limit.*2026-10-01/ })
        .click();
      await expect(
        page.getByText(/1 event · 1 session · 1 project/),
      ).toBeVisible();
      await expect(
        page
          .getByRole("listitem")
          .filter({ hasText: "rate_limit" })
          .getByRole("link")
          .first(),
      ).toBeVisible();
      await page.getByRole("button", { name: "Clear error selection" }).click();
      await expect(page.getByText("Latest 100 events")).toBeVisible();
      await page.getByRole("button", { name: "Next occurrences" }).click();
      await expect(page.getByText("5–8 of 100")).toBeVisible();
    },
    (fixtures) => {
      const events = Array.from({ length: 101 }, (_, i) =>
        JSON.stringify({
          type: "assistant",
          sessionId: SESSION,
          cwd: "/tmp/test-project",
          timestamp:
            i === 1
              ? "2026-09-30T10:00:00Z"
              : i
                ? "2026-10-14T10:00:00Z"
                : "2026-10-01T10:00:00Z",
          uuid: "err-" + i,
          isApiErrorMessage: true,
          error: i ? "server_error" : "rate_limit",
          message: {
            id: "err-" + i,
            role: "assistant",
            content: [{ type: "text", text: "error" }],
          },
        }),
      );
      appendFileSync(
        join(fixtures, "projects/test-project", SESSION + ".jsonl"),
        "\n" + events.join("\n") + "\n",
      );
    },
  );
});

async function withArchive(
  use: (origin: string, sessionFile: string) => Promise<void>,
  prepare?: (fixtures: string) => void,
) {
  test.setTimeout(180_000);
  const dir = mkdtempSync(join(tmpdir(), "ccpeek-live-"));
  const fixtures = join(dir, "testdata");
  cpSync("testdata", fixtures, { recursive: true });
  prepare?.(fixtures);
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
    ],
    {
      env: {
        ...process.env,
        PI_CODING_AGENT_DIR: join(fixtures, "agents/pi"),
        CODEX_HOME: join(fixtures, "agents/codex"),
        OPENCODE_DATA_DIR: join(fixtures, "agents/opencode"),
        ANTIGRAVITY_DATA_DIR: join(fixtures, "agents/antigravity"),
        CCPEEK_NO_PRICING_REFRESH: "1",
      },
      stdio: "ignore",
    },
  );
  try {
    await waitReady(origin, server);
    await use(
      origin,
      join(fixtures, "projects/test-project", `${SESSION}.jsonl`),
    );
  } finally {
    server.kill("SIGTERM");
    rmSync(dir, { recursive: true, force: true });
  }
}

test("Find keeps the inspected call when a newer match arrives", async ({
  page,
}) =>
  withArchive(async (origin, sessionFile) => {
    await page.goto(`${origin}/find?q=middleware&kind=file`);
    const rows = page.getByRole("button", { name: /^file ·/i });
    await rows.nth(1).click();
    const before = await rows.count();
    const source = page.getByRole("link", { name: "Open in Trace" });
    const href = await source.getAttribute("href");
    appendFileSync(
      sessionFile,
      JSON.stringify({
        type: "assistant",
        uuid: "newer-read",
        sessionId: SESSION,
        timestamp: "2026-10-10T12:00:00Z",
        message: {
          role: "assistant",
          content: [
            {
              type: "tool_use",
              id: "read-new",
              name: "Read",
              input: { file_path: "middleware/new.go" },
            },
          ],
        },
      }) + "\n",
    );
    await expect(rows).toHaveCount(before + 1, { timeout: 30000 });
    await expect(source).toHaveAttribute("href", href!);
  }));

test("Subagents shows nested timing, folds a branch and inspects a child", async ({
  page,
}) =>
  withArchive(
    async (origin) => {
      await page.goto(
        `${origin}/sessions/claude-code/${SESSION}?tab=subagents`,
      );
      const leaf = page.getByRole("button", { name: /Review results/ });
      await leaf.click();
      await expect(
        page.getByRole("heading", { name: "Review results" }),
      ).toBeVisible();
      await expect(leaf).toContainText("2m");
      await page.getByRole("button", { name: /Collapse Check logs/ }).click();
      await expect(leaf).toHaveCount(0);
      await expect(
        page.getByRole("heading", { name: "Check logs" }),
      ).toBeVisible();
    },
    (fixtures) => {
      const dir = join(fixtures, "projects/test-project", SESSION, "subagents");
      const nested = join(dir, "workflows/wf_1");
      mkdirSync(nested, { recursive: true });
      for (const [root, id, title] of [
        [dir, "a1", "Check logs"],
        [nested, "b2", "Review results"],
      ]) {
        writeFileSync(
          join(root, `agent-${id}.jsonl`),
          [1, 3]
            .map((n) =>
              JSON.stringify({
                type: "user",
                sessionId: SESSION,
                uuid: id + n,
                timestamp: `2026-07-01T10:0${n}:00Z`,
                message: { role: "user", content: title },
              }),
            )
            .join("\n") + "\n",
        );
      }
      writeFileSync(
        join(nested, "agent-b2.meta.json"),
        JSON.stringify({ parentAgentId: "a1", agentType: "workflow-subagent" }),
      );
    },
  ));

test("Overview moves live sessions into Active now and back without duplicates", async ({
  page,
}) =>
  withArchive(async (origin, file) => {
    const timestamp = "2027-03-01T10:00:00Z";
    await page.clock.install({ time: new Date(timestamp) });
    await page.goto(origin);
    await page.setViewportSize({ width: 320, height: 780 });
    const heading = page.getByRole("heading", { name: /Active now/ });
    const session = page.locator(`a[href="/sessions/claude-code/${SESSION}"]`);
    await expect(session).toHaveCount(1);
    await expect(heading).toHaveCount(0);
    appendFileSync(
      file,
      JSON.stringify({
        type: "user",
        timestamp,
        uuid: "dashboard-update",
        sessionId: SESSION,
        message: { role: "user", content: "Update archive" },
      }) + "\n",
    );
    await expect(heading).toBeVisible({ timeout: 15000 });
    await expect(session).toHaveCount(1);
    await expect(
      session.getByRole("img", { name: /last 2 minutes/ }),
    ).toBeVisible();
    expect(
      await session.evaluate((el) => el.scrollWidth - el.clientWidth),
    ).toBeLessThanOrEqual(1);
    await page.clock.fastForward(120000);
    await expect(heading).toHaveCount(0);
    await expect(session).toHaveCount(1);
    await session.click();
    await expect(page).toHaveURL(new RegExp(SESSION));
  }));

test("Projects pins live updates once, respects filters and expires idle sessions", async ({
  page,
}) =>
  withArchive(async (origin, sessionFile) => {
    const timestamp = "2027-03-01T10:00:00Z";
    await page.clock.install({ time: new Date(timestamp) });
    await page.setViewportSize({ width: 1366, height: 840 });
    await page.goto(`${origin}/sessions`);
    const heading = page.getByRole("heading", { name: /Active now/ });
    const project = page.getByRole("button", { name: /test-project/ });
    const session = page.locator(`a[href="/sessions/claude-code/${SESSION}"]`);
    await expect(session).toHaveCount(1);
    await expect(heading).toHaveCount(0);
    appendFileSync(
      sessionFile,
      JSON.stringify({
        type: "user",
        timestamp,
        uuid: "active-session",
        sessionId: SESSION,
        cwd: "/tmp/test-project",
        message: { role: "user", content: "Check recent activity" },
      }) + "\n",
    );
    await expect(heading).toBeVisible({ timeout: 15000 });
    await expect(page.locator("ul li a").first()).toHaveAttribute(
      "href",
      `/sessions/claude-code/${SESSION}`,
    );
    const dot = session.getByRole("img", { name: /last 2 minutes/ });
    await expect(dot).toBeVisible();
    await expect(
      project.getByRole("img", { name: /last 2 minutes/ }),
    ).toBeVisible();
    await page.emulateMedia({ reducedMotion: "reduce" });
    await expect(dot).toHaveCSS("animation-name", "pulse");
    await page.mouse.move(900, 600);
    await page.mouse.wheel(0, 550);
    await expect
      .poll(() => page.evaluate(() => window.scrollY))
      .toBeGreaterThan(300);
    // Check the whole sticky card. Chromium rounds its inner clip edge
    // separately from the heading when a row has a fractional height.
    await expect(page.locator(".active-sessions")).toBeInViewport({ ratio: 1 });
    await expect(session).toBeInViewport({ ratio: 1 });
    expect((await heading.boundingBox())!.y).toBeGreaterThanOrEqual(
      (await page.locator("aside nav").boundingBox())!.height,
    );
    await page.evaluate(() => window.scrollTo(0, 0));
    await page.getByRole("button", { name: "Preview activity" }).click();
    const preview = page.getByRole("region", { name: "Recent activity" });
    await expect(preview).toContainText("Check recent activity");
    await expect(page.getByLabel("Preview session")).toHaveValue("");
    await page.getByLabel("Preview session").selectOption({ index: 1 });
    await expect(preview).toContainText("Latest calls");
    await page.getByRole("button", { name: "Close preview" }).click();
    await expect(preview).toHaveCount(0);
    await page.getByLabel("Filter by agent").selectOption("codex");
    await expect(session).toHaveCount(0);
    await expect(heading).toHaveCount(0);
    await page.getByLabel("Filter by agent").selectOption("");
    await expect(heading).toBeVisible();
    await expect(session).toHaveCount(1);
    await page.clock.fastForward(120000);
    await expect(heading).toHaveCount(0);
    await expect(dot).toHaveCount(0);
    await expect(
      project.getByRole("img", { name: /last 2 minutes/ }),
    ).toHaveCount(0);
    await expect(session).toHaveCount(1);
  }));

test("an open transcript shows appended messages without a reload", async ({
  page,
}) =>
  withArchive(async (origin, sessionFile) => {
    let navigations = 0;
    page.on("request", (request) => {
      if (request.isNavigationRequest() && request.frame() === page.mainFrame())
        navigations++;
    });
    await page.goto(`${origin}/sessions/claude-code/${SESSION}`);
    await expect(
      page.locator("[id^=seq-]").getByText("Done, this looks solid. Thanks!"),
    ).toBeVisible();

    const newest = await page.context().newPage();
    await newest.goto(page.url());
    await newest
      .getByRole("combobox", { name: "Message order" })
      .selectOption("newest");
    const first = newest.locator("[id^=seq-]").first();
    await expect(first).toHaveAttribute("id", "seq-9");

    // From here on, only the changed suffix may be fetched: a refetch
    // from seq 0 would mean the whole transcript was reloaded.
    const transcriptStarts: number[] = [];
    page.on("request", (request) => {
      const url = new URL(request.url());
      if (url.pathname.endsWith(`/${SESSION}/transcript`))
        transcriptStarts.push(Number(url.searchParams.get("from_seq") ?? 0));
    });

    const image = await page.screenshot({
      clip: { x: 0, y: 0, width: 400, height: 240 },
    });
    appendFileSync(
      sessionFile,
      JSON.stringify({
        type: "user",
        timestamp: "2025-06-10T09:18:00Z",
        uuid: "u-live-1",
        message: {
          role: "user",
          content: [
            { type: "text", text: "A live line from the e2e test" },
            ...[image, image].map((data) => ({
              type: "image",
              source: {
                type: "base64",
                media_type: "image/png",
                data: data.toString("base64"),
              },
            })),
          ],
        },
        sessionId: SESSION,
        cwd: "/tmp/test-project",
        gitBranch: "feat/jwt-auth",
      }) + "\n",
    );

    await expect(
      page.locator("[id^=seq-]").getByText("A live line from the e2e test"),
    ).toBeVisible({
      timeout: 30_000,
    });
    await expect(first).toContainText("A live line from the e2e test", {
      timeout: 30000,
    });
    await expect(first).toBeInViewport();
    await newest.close();
    const thumbnail = page.getByRole("img", { name: /Image 1 of message/ });
    const src = await thumbnail.getAttribute("src");
    await thumbnail.click();
    const lightbox = page.getByRole("dialog", { name: /Image 1 of message/ });
    await expect(lightbox.getByRole("img")).toBeVisible();
    await expect(
      lightbox.getByRole("link", { name: "Open original" }),
    ).toHaveAttribute("href", src ?? "");
    await lightbox.getByRole("button", { name: "Next image" }).click();
    await expect(
      page.getByRole("dialog", { name: /Image 2 of message/ }),
    ).toBeVisible();
    await page.keyboard.press("ArrowLeft");
    await expect(lightbox).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(lightbox).toBeHidden();
    await thumbnail.click();
    await page.mouse.click(1, 1);
    await expect(lightbox).toBeHidden();
    await expect(thumbnail.locator("..")).toBeFocused();
    expect(navigations).toBe(1);
    expect(transcriptStarts.length).toBeGreaterThan(0);
    expect(Math.min(...transcriptStarts)).toBeGreaterThan(0);
  }));

test("a tool screenshot stays with its call, outside Talk and the prompt list", async ({
  page,
}) =>
  withArchive(async (origin, sessionFile) => {
    const image = await page.screenshot({
      clip: { x: 0, y: 0, width: 64, height: 64 },
    });
    const rows = [
      [
        "assistant",
        [
          {
            type: "tool_use",
            id: "capture",
            name: "browser_screenshot",
            input: {},
          },
        ],
      ],
      [
        "user",
        [
          {
            type: "tool_result",
            tool_use_id: "capture",
            content: [
              {
                type: "image",
                source: {
                  type: "base64",
                  media_type: "image/png",
                  data: image.toString("base64"),
                },
              },
            ],
          },
        ],
      ],
      ["user", "<task-notification><status>done</status></task-notification>"],
      ["user", "Compare the labels."],
    ] as const;
    appendFileSync(
      sessionFile,
      rows
        .map(([role, content], i) =>
          JSON.stringify({
            type: role,
            uuid: "gallery-" + i,
            timestamp: "2026-07-03T10:01:0" + i + "Z",
            sessionId: SESSION,
            message: { role, content },
          }),
        )
        .join("\n") + "\n",
    );
    await page.goto(`${origin}/sessions/claude-code/${SESSION}`);
    const prompts = page.getByLabel("Jump to prompt");
    await expect(prompts).toContainText("Compare the labels.", {
      timeout: 30000,
    });
    await expect(prompts).not.toContainText("task-notification");
    await expect(prompts).not.toContainText("Image only");
    const list = page.locator("ol").first();
    const screenshots = list.getByRole("img", {
      name: /^Image \d+ of message #/,
    });
    await expect(screenshots).toHaveCount(0);
    await list.getByRole("button", { name: /1 call · 1 image/ }).click();
    const call = list.getByRole("button", { name: /browser_screenshot/ });
    await call.click();
    await expect(
      call.locator("..").getByRole("img", { name: /^Image \d+ of message #/ }),
    ).toBeVisible();
    await expect(list).not.toContainText("base64");
    await page.getByRole("radio", { name: "Talk" }).click();
    await expect(screenshots).toHaveCount(0);
    await expect(list).toContainText("Compare the labels.");
  }));

test("each file read expands in place with its own recorded result", async ({
  page,
}) =>
  withArchive(async (origin, sessionFile) => {
    const calls = ["alpha.ts", "beta.ts"].map((file, i) => ({
      type: "tool_use",
      id: "inline-" + i,
      name: "Read",
      input: { file_path: file },
    }));
    const results = calls.map((call, i) => ({
      type: "tool_result",
      tool_use_id: call.id,
      content: "file contents " + i,
    }));
    appendFileSync(
      sessionFile,
      [calls, results]
        .map((content, i) => {
          const role = i === 0 ? "assistant" : "user";
          return JSON.stringify({
            type: role,
            uuid: "inline-files-" + i,
            timestamp: "2026-07-03T10:00:0" + i + "Z",
            sessionId: SESSION,
            message: { role, content },
          });
        })
        .join("\n") + "\n",
    );
    await page.goto(`${origin}/sessions/claude-code/${SESSION}`);
    const first = page.getByRole("button", { name: /Read.*alpha.ts/ });
    const second = page.getByRole("button", { name: /Read.*beta.ts/ });
    const group = page.locator("ol").getByRole("button", { name: /2 calls/ });
    await expect(group).toBeVisible({ timeout: 30000 });
    await group.click();
    await expect(first).toBeVisible();
    const prompts = page.getByLabel("Jump to prompt");
    await expect(prompts).not.toContainText("(no text)");
    await expect(prompts).toContainText("Done, this looks solid.");
    await first.click();
    await second.click();
    const result = page.getByText("file contents 0", { exact: true });
    await expect(result).toBeVisible();
    await expect(
      page.getByText("file contents 1", { exact: true }),
    ).toBeVisible();
    await expect(page.getByText("alpha.ts", { exact: true })).toHaveCount(1);
    expect((await result.boundingBox())!.y).toBeLessThan(
      (await second.boundingBox())!.y,
    );
    await first.click();
    await expect(result).toBeHidden();
    await expect(second).toHaveAttribute("aria-expanded", "true");
  }));

test("a live usage refresh keeps the chart filter and includes new activity inside it", async ({
  page,
}) =>
  withArchive(async (origin, sessionFile) => {
    await page.goto(`${origin}/usage`);
    await selectRecentDays(page);
    const table = page.locator("table tbody").first();
    await expect(table).toContainText("2026-07-05");
    await expect(table).not.toContainText("2025-07-06");
    const range = await page.getByRole("status").innerText();
    appendFileSync(
      sessionFile,
      JSON.stringify({
        type: "assistant",
        timestamp: "2026-07-03T09:18:00Z",
        uuid: "live-usage",
        sessionId: SESSION,
        message: {
          id: "live-request",
          role: "assistant",
          model: "claude-sonnet-5",
          content: [{ type: "text", text: "A new reply" }],
          usage: { input_tokens: 200, output_tokens: 30 },
        },
      }) + "\n",
    );
    await expect(table).toContainText("2026-07-03", { timeout: 30000 });
    await expect(page.getByRole("status")).toHaveText(range);
    await expect(table).not.toContainText("2025-07-06");
    await page.getByRole("button", { name: "Reset chart zoom" }).click();
    await expect(table).toContainText("2025-07-06");
  }));
