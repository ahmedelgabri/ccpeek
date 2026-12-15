import { test, expect } from "@playwright/test";

// Smoke coverage for the SPA served at / and its /api/v1 backend
// (the v2.0 cutover serves the SPA at the root).

test.describe("SPA", () => {
  test("serves the overview shell", async ({ page }) => {
    await page.goto("/");
    await expect(page).toHaveTitle("CCPeek");
    // Headline stat tiles render (fixture corpus has sessions).
    await expect(
      page.getByText("Sessions", { exact: true }).first(),
    ).toBeVisible();
  });

  test("lists sessions grouped by day", async ({ page }) => {
    await page.goto("/sessions");
    await expect(page.locator("ul li a").first()).toBeVisible();
  });

  test("navigates to a session detail with transcript", async ({ page }) => {
    await page.goto("/sessions");
    await page.locator("ul li a").first().click();
    await expect(page).toHaveURL(/\/sessions\//);
    await expect(page.getByRole("tab", { name: /transcript/ })).toBeVisible();
    // Stat tiles include cost.
    await expect(page.getByText("Cost", { exact: true })).toBeVisible();
  });

  test("usage explorer groups by model", async ({ page }) => {
    await page.goto("/usage");
    await page.getByRole("radio", { name: "model" }).click();
    // The v1 e2e corpus predates usage capture, so either rollup rows or
    // the explicit empty state must render — never a broken page.
    await expect(
      page
        .locator("table tbody tr")
        .first()
        .or(page.getByText(/No usage (recorded yet|in this range)\./)),
    ).toBeVisible();
  });

  // The palette opens in JUMP mode — pages only, no query — and search is
  // an action you step into, carrying whatever has been typed.
  test("the palette keeps focus off the page and returns it on dismissal", async ({
    page,
  }) => {
    await page.goto("/sessions");
    const search = page.getByRole("button", { name: "Search", exact: true });
    await search.click();
    const palette = page.getByRole("dialog", { name: "Command palette" });
    const jump = palette.getByLabel("Jump to a page");
    await expect(jump).toBeFocused();
    await page.keyboard.press("Shift+Tab");
    expect(
      await palette.evaluate(
        (e) =>
          document.activeElement === document.body ||
          e.contains(document.activeElement),
      ),
    ).toBe(true);
    await jump.fill("middleware");
    await jump.press("Enter");
    await expect(palette.getByLabel("Search query")).toBeFocused();
    await page.keyboard.press("Escape");
    await expect(jump).toBeFocused();
    await page.keyboard.press("Escape");
    await expect(search).toBeFocused();
    await search.click();
    await page.mouse.click(5, 5);
    await expect(palette).toBeHidden();
    await expect(search).toBeFocused();
  });

  test("the palette jumps to a page", async ({ page }) => {
    await page.goto("/");
    await page.keyboard.press("ControlOrMeta+k");
    const palette = page.getByRole("dialog", { name: /palette/i });
    await expect(palette).toBeVisible();
    await palette.getByLabel("Jump to a page").fill("usage");
    await palette.getByRole("button", { name: "Usage", exact: true }).click();
    await expect(page).toHaveURL(/\/usage$/);
  });

  test("the palette searches once search is chosen", async ({ page }) => {
    await page.goto("/");
    await page.keyboard.press("ControlOrMeta+k");
    const palette = page.getByRole("dialog", { name: /palette/i });
    await palette.getByLabel("Jump to a page").fill("hello");
    // The typed text carries into search rather than being discarded.
    await palette.getByRole("button", { name: /^Search history for/ }).click();
    // Exact: the results group heading is "Matches"; a loose match also
    // catches the footer's "N matches" count and "No matches for…", so
    // strict mode sees two elements once results land.
    await expect(palette.getByText("Matches", { exact: true })).toBeVisible({
      timeout: 10_000,
    });
    const input = palette.getByLabel("Search query");
    await input.fill("middleware");
    await input.press("ControlOrMeta+Enter");
    await expect(page).toHaveURL("/find?q=middleware");
    await expect(
      page.getByRole("region", { name: "Match preview" }),
    ).toContainText(/middleware/i);
  });

  test("palette opens the same filtered file matches in Find", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 844, height: 320 });
    await page.goto("/search?q=middleware");
    const palette = page.getByRole("dialog", { name: /palette/i });
    await palette.getByLabel("Filter by agent").selectOption("claude-code");
    await palette.getByLabel("Project path").fill("test-project");
    await palette.getByLabel("Search in").selectOption("file");
    const first = palette
      .getByRole("button", { name: /file.*middleware/i })
      .first();
    await expect(first).toBeVisible();
    const snippet = await first.locator("p").innerText();
    const all = palette.getByRole("link", { name: "View all results" });
    await expect(all).toBeInViewport({ ratio: 1 });
    await all.click();
    await expect(palette).toBeHidden();
    await expect(page.getByLabel("Search archive")).toHaveValue("middleware");
    await expect(page.getByLabel("Filter by agent")).toHaveValue("claude-code");
    await expect(page.getByLabel("Project path")).toHaveValue("test-project");
    await expect(page.getByRole("button", { name: /^Files / })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    await expect(
      page.getByRole("region", { name: "Match preview" }),
    ).toContainText(snippet);
  });

  test("palette opens command hits at the exact call", async ({
    page,
    request,
  }) => {
    const response = await request.get("/api/v1/find?query=-bench");
    const command = (await response.json()).data.hits.find(
      (hit: { docType: string }) => hit.docType === "command",
    );
    await page.goto("/search?q=-bench");
    const palette = page.getByRole("dialog", { name: /palette/i });
    await palette
      .getByRole("button", { name: /command.*-bench/i })
      .first()
      .click();
    await expect(page).toHaveURL(
      `/sessions/${command.agent}/${command.sessionId}?tab=trace&call=${command.toolSeq}`,
    );
    await expect(
      page.getByRole("region", { name: "Selected call" }),
    ).toContainText("-bench");
  });

  test("commands browser lists shell commands", async ({ page }) => {
    await page.goto("/commands");
    await expect(
      page
        .getByRole("region", { name: "Run history" })
        .locator("pre")
        .first()
        .or(page.getByText("No commands match.")),
    ).toBeVisible();
  });
});

test.describe("/api/v1", () => {
  test("sessions endpoint returns the envelope", async ({ request }) => {
    const res = await request.get("/api/v1/sessions?limit=5");
    expect(res.ok()).toBeTruthy();
    const body = await res.json();
    expect(body.schema).toBe("ccpeek/v1");
    expect(Array.isArray(body.data)).toBeTruthy();
  });

  test("usage endpoint rejects bogus groups", async ({ request }) => {
    const res = await request.get("/api/v1/usage?group=bogus");
    expect(res.status()).toBe(400);
  });

  test("stats endpoint returns overview counts", async ({ request }) => {
    const res = await request.get("/api/v1/stats");
    expect(res.ok()).toBeTruthy();
    const body = await res.json();
    expect(body.data.sessions).toBeGreaterThan(0);
  });

  test("agent filters keep named options and use local logos for results", async ({
    page,
  }) => {
    await page.goto("/sessions");
    const picker = page.getByLabel("Filter by agent");
    await expect(picker.locator("option")).toHaveCount(6);
    for (const agent of [
      "claude-code",
      "codex",
      "opencode",
      "pi",
      "antigravity",
    ]) {
      await picker.selectOption(agent);
      await expect(picker.locator("option:checked")).toHaveText(agent);
      const mark = page
        .getByRole("link")
        .getByRole("img", { name: agent, exact: true })
        .first();
      await expect(mark).toBeVisible();
      await expect
        .poll(() => mark.evaluate((el: HTMLImageElement) => el.naturalWidth))
        .toBeGreaterThan(0);
      expect(await mark.getAttribute("src")).toMatch(/^(?:data:image\/svg|\/)/);
    }
  });

  test("all five agents ingest their fixture corpora", async ({ request }) => {
    const res = await request.get("/api/v1/stats");
    const body = await res.json();
    const agents = (body.data.agents ?? []).map(
      (a: { agent: string }) => a.agent,
    );
    expect(agents).toEqual(
      expect.arrayContaining([
        "antigravity",
        "claude-code",
        "codex",
        "opencode",
        "pi",
      ]),
    );
  });

  test("commands endpoint exports shell history", async ({ request }) => {
    const res = await request.get("/api/v1/commands?format=zsh&limit=5");
    expect(res.ok()).toBeTruthy();
    expect(res.headers()["content-type"]).toContain("text/plain");
  });
});

test.describe("resilience", () => {
  // The app had no error boundary: any uncaught render error unmounted
  // the whole tree and left a blank page with the reason only in the
  // console. An unknown URL must say so, with the shell still usable.
  test("an unknown route explains itself instead of blanking", async ({
    page,
  }) => {
    await page.goto("/no-such-view");
    await expect(page.getByText("Nothing here.")).toBeVisible();
    // The shell survives: navigation is still there and still works.
    await page.getByRole("link", { name: "Back to the overview" }).click();
    await expect(page).toHaveURL(/\/$/);
    await expect(
      page.getByText("Sessions", { exact: true }).first(),
    ).toBeVisible();
  });

  // A non-JSON error reply used to surface as "Unexpected token < in
  // JSON" because the client parsed before checking the status. The Host
  // guard returns exactly such a reply.
  test("rejects a rebound Host with a plain-text 403", async ({ request }) => {
    const res = await request.get("/api/v1/sessions", {
      headers: { Host: "evil.example" },
    });
    expect(res.status()).toBe(403);
    expect(res.headers()["content-type"]).toContain("text/plain");
    expect(await res.text()).toContain("127.0.0.1 only");
  });

  // Search hits keep literal brackets literal: the FTS delimiters used to
  // be [ and ], indistinguishable from brackets in source code. The
  // control characters that replaced them must never reach the DOM.
  test("search marks matches without leaking delimiters", async ({ page }) => {
    await page.goto("/");
    await page.keyboard.press("ControlOrMeta+k");
    const palette = page.getByRole("dialog", { name: /palette/i });
    await palette.getByLabel("Jump to a page").fill("rate");
    await palette.getByRole("button", { name: /^Search history for/ }).click();
    const marked = palette.locator("mark").first();
    await expect(marked).toBeVisible({ timeout: 10_000 });
    const text = await palette.innerText();
    expect(text).not.toContain("\u0002");
    expect(text).not.toContain("\u0003");
  });
});
