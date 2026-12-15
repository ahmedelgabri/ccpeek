import { test, expect } from "@playwright/test";

const session = "/sessions/claude-code/11111111-aaaa-bbbb-cccc-111111111111";

test("session token mix stays visible on transcript and playback tabs", async ({
  page,
}) => {
  await page.goto("/sessions/pi/9f8e7d6c-1111-2222-3333-444455556666");
  const mix = page.getByRole("region", { name: "Token mix" });
  for (const tab of ["transcript", "trace", "replay"]) {
    await page.getByRole("tab", { name: tab, exact: true }).click();
    await expect(mix).toBeVisible();
    await expect(mix).toContainText("cache read");
  }
});

test("prompt rail shows turn activity and opens the corresponding transcript row", async ({
  page,
}) => {
  await page.setViewportSize({ width: 1366, height: 840 });
  await page.goto(session);
  const rail = page.getByRole("navigation", { name: "Loaded prompts" });
  const turn = rail.getByRole("button", { name: /Looks good, go ahead/ });
  await expect(turn).toContainText(/\d+ tool/);
  await turn.click();
  await expect(page.locator("#seq-3")).toBeInViewport();
  await expect(page).toHaveURL(/seq=3/);
  await expect(turn).toHaveAttribute("aria-pressed", "true");
  await rail
    .getByRole("button", { name: /^Change .*middleware\/auth.go/ })
    .click();
  await expect(
    page.getByRole("button", { name: /^Edit.*middleware\/auth.go/ }),
  ).toHaveAttribute("aria-expanded", "true");
});

test("a session title and its trace link both fit on a phone", async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/sessions");
  const title = page.getByText("profile-login-performance", { exact: true });
  await expect(title).toBeVisible();
  expect(await title.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(
    true,
  );
  await expect(
    page.getByRole("link", { name: "Trace: profile-login-performance" }),
  ).toBeInViewport({ ratio: 1 });
});

test("direct links keep the selected tab visible on a phone", async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(
    "/sessions/pi/9f8e7d6c-1111-2222-3333-444455556666?tab=context",
  );
  await expect(
    page.getByRole("tab", { name: "context", selected: true }),
  ).toBeInViewport({ ratio: 1 });
});

test("trace tracks select the nearest call and cycle through calls of one kind", async ({
  page,
}) => {
  await page.goto(session + "?tab=trace");
  const prompt = page.getByRole("button", { name: "Next prompt" });
  await prompt.press("Enter");
  await expect(page.getByLabel("Prompt context")).toContainText(
    "Looks good, go ahead",
  );
  const writes = page.getByRole("button", { name: "Next file write" });
  await expect(writes).toBeVisible();
  const position = page.getByRole("slider", { name: "Tool call" });
  await writes.press("Enter");
  await expect(position).toHaveValue("3");
  await writes.press("Enter");
  await expect(position).toHaveValue("5");
  await writes.click({ position: { x: 1, y: 8 } });
  await expect(position).toHaveValue("3");
  await expect(
    page.getByRole("region", { name: "Selected call" }),
  ).toContainText("Write");
});

test("replay includes prompts, tool calls and responses in transcript order", async ({
  page,
}) => {
  await page.goto(session + "?tab=replay");
  const seek = page.getByRole("slider", { name: "Replay event" });
  await expect(seek).toBeVisible();
  const inspector = page.getByRole("region", { name: "Selected call" });
  await expect(inspector).toContainText("Prompt");
  await expect(inspector).toContainText("JWT");
  await expect(page.getByRole("button", { name: "Show tracks" })).toBeVisible();
  await seek.press("End");
  await page.getByRole("button", { name: "First event" }).click();
  await expect(seek).toHaveValue("1");
  await page.getByRole("button", { name: "Show tracks" }).click();
  await expect(page.getByRole("button", { name: "Next prompt" })).toBeVisible();
  await page
    .getByRole("button", { name: /Edit.*middleware\/auth.go/ })
    .first()
    .click();
  await expect(
    inspector.locator("diffs-container [data-line]").first(),
  ).toBeVisible();
  await inspector.getByRole("button", { name: /↗ #/ }).click();
  await expect(page).toHaveURL(/seq=\d+/);
});

test("Replay shortcuts and call links retain the selected edit", async ({
  page,
}) => {
  await page.goto(session + "?tab=replay");
  const seek = page.getByRole("slider", { name: "Replay event" });
  await expect(seek).toBeVisible();
  await page.keyboard.press("ControlOrMeta+k");
  await expect(page.getByLabel("Jump to a page")).toBeFocused();
  await page.keyboard.press("Shift+Tab");
  await page.keyboard.press("]");
  await page.keyboard.press("Escape");
  await expect(seek).toHaveValue("1");
  await page.keyboard.press("]");
  await expect(seek).toHaveValue("2");
  await page.keyboard.press("0");
  await expect(seek).toHaveValue("1");
  await page
    .getByRole("button", { name: /Edit.*middleware\/auth.go/ })
    .first()
    .click();
  const inspector = page.getByRole("region", { name: "Selected call" });
  await inspector.getByRole("link", { name: "Open in Trace" }).click();
  await expect(inspector.getByLabel("Prompt context")).toContainText(
    "Looks good, go ahead",
  );
  await inspector.getByRole("link", { name: "Open in Files" }).click();
  await expect(
    page.getByRole("region", { name: "Change history" }),
  ).toContainText("middleware/auth.go");
  await expect(inspector).toContainText("Edit");
  await expect(
    page.getByRole("button", { name: /middleware\/auth.go.*edit/ }).first(),
  ).toHaveAttribute("aria-pressed", "true");
  await inspector.getByRole("link", { name: "Open in Replay" }).click();
  await expect(seek).toBeVisible();
  await expect(inspector).toContainText("Edit");
});

test("Context keeps the chart and compactions still while scrubbing", async ({
  page,
}) => {
  await page.setViewportSize({ width: 1024, height: 900 });
  await page.goto(
    "/sessions/pi/9f8e7d6c-1111-2222-3333-444455556666?tab=context",
  );
  const chart = page.getByRole("img", { name: /^Prompt tokens across/ });
  const slider = page.getByRole("slider", { name: "Model request" });
  const compactions = page.getByText("Compactions", { exact: true });
  const positions = () =>
    Promise.all(
      [chart, slider, compactions].map((el) =>
        el.evaluate((node) => node.getBoundingClientRect().top),
      ),
    );
  await expect(slider).toHaveValue("3");
  const before = await positions();
  await chart.hover({ position: { x: 10, y: 80 } });
  await expect(slider).toHaveValue("1");
  await expect(page.getByLabel("Request preview")).toContainText(
    "login handler",
  );
  expect(await positions()).toEqual(before);
});

test("Context previews recorded requests without inventing post-compaction usage", async ({
  page,
}) => {
  await page.goto(
    "/sessions/pi/9f8e7d6c-1111-2222-3333-444455556666?tab=context",
  );
  await expect(page.getByLabel("Request preview")).toBeVisible();
  await expect(page.getByText("No later recorded request")).toBeVisible();
});

test("chronological edits and request samples link to their source messages", async ({
  page,
}) => {
  await page.goto(session + "?tab=files");
  await page.getByRole("button", { name: "Change history" }).click();
  const changes = page.getByRole("region", { name: "Change history" });
  await expect(
    changes.locator("diffs-container [data-line]").first(),
  ).toBeVisible();
  const layout = changes.getByRole("button", { name: "Split diff" });
  await layout.click();
  await expect(changes.locator("diffs-container [data-code]")).toHaveCount(2);
  await changes.getByRole("button", { name: "Unified diff" }).click();
  await expect(changes.locator("diffs-container [data-code]")).toHaveCount(1);
  await changes.getByRole("button", { name: /↗ #/ }).click();
  await expect(page).toHaveURL(/seq=\d+/);
  await page.goto(
    "/sessions/pi/9f8e7d6c-1111-2222-3333-444455556666?tab=context",
  );
  await expect(
    page.getByRole("slider", { name: "Model request" }),
  ).toBeVisible();
  const request = page.getByRole("slider", { name: "Model request" });
  await request.press("Home");
  await expect(request).toHaveAttribute(
    "aria-valuetext",
    /^1 of 3 · 9.6k prompt tokens/,
  );
  await page
    .getByRole("button", { name: "Open request in transcript" })
    .click();
  await expect(page).toHaveURL(/seq=\d+/);
});

test("Projects keeps messages, tokens and cost together in compact and regular rows", async ({
  page,
}) => {
  await page.goto("/sessions?agent=codex");
  const sessionRow = page
    .getByRole("link")
    .filter({ hasText: "profile-login-performance" });
  for (const width of [1366, 390]) {
    await page.setViewportSize({ width, height: 844 });
    for (const compact of [false, true]) {
      if (compact) await page.getByRole("button", { name: "compact" }).click();
      await expect(
        sessionRow.getByRole("img", { name: "codex", exact: true }),
      ).toBeVisible();
      await expect(sessionRow).not.toContainText("codex");
      await expect(
        sessionRow.getByText("3 messages", { exact: true }),
      ).toBeVisible();
      await expect(
        sessionRow.getByText("12.2k tokens", { exact: true }),
      ).toBeVisible();
      await expect(
        sessionRow.getByText("$0.022", { exact: true }),
      ).toBeVisible();
    }
    await page.getByRole("button", { name: "compact" }).click();
  }
});

test("Projects opens Compare with a selected session and timed activity", async ({
  page,
}) => {
  await page.goto("/sessions");
  const compare = page.getByRole("link", {
    name: /^Compare: Refactor the auth middleware/,
  });
  await compare.click();
  await expect(page).toHaveURL(/compare\?a=claude-code.*11111111/);
});
test("Scan separates scan completion from last index warnings", async ({
  page,
}) => {
  await page.goto("/scan");
  await expect(page.getByText(/Last completed scan/)).toBeVisible();
  await expect(page.getByText(/Latest index run/)).toBeVisible();
});

test("overview links to activity, usage separates pricing sources and comparison links to traces", async ({
  page,
}) => {
  await page.goto("/");
  const agents = page.getByRole("table", { name: "Agents" });
  const codex = agents.getByRole("link", { name: "codex", exact: true });
  await expect(codex).toHaveText("codex");
  await expect(codex.locator("img")).toBeVisible();
  await expect(
    page.getByRole("link", { name: "Browse projects" }),
  ).toHaveAttribute("href", "/sessions");
  await expect(
    page.getByRole("link", { name: "Live", exact: true }),
  ).toHaveCount(0);
  await page.goto("/usage");
  const mix = page.getByRole("region", { name: "Cost sources" });
  await expect(mix).toContainText("Reported");
  await expect(mix).toContainText("Estimated");
  const a = "claude-code|11111111-aaaa-bbbb-cccc-111111111111";
  const b = "claude-code|22222222-aaaa-bbbb-cccc-222222222222";
  await page.goto("/compare?" + new URLSearchParams({ a, b }));
  const trace = page.getByRole("link", { name: "Trace A" });
  await expect(trace).toHaveAttribute("href", session + "?tab=trace");
  await expect(
    trace.getByRole("img", { name: /Latest calls/ }).first(),
  ).toBeVisible();
  await expect(page.getByRole("listbox")).toHaveCount(0);
  await page.getByRole("button", { name: "Change Session A" }).click();
  await expect(page.getByRole("listbox", { name: "Session A" })).toBeVisible();
  await page.getByRole("button", { name: "Swap compared sessions" }).click();
  await expect(trace).toHaveAttribute("href", /22222222.*tab=trace/);
});

test("Overview opens sessions with recorded activity in the selected UTC hour", async ({
  page,
}) => {
  await page.goto("/");
  await page.getByRole("radio", { name: "By hour" }).click();
  await page.getByLabel("Week ending").fill("2026-07-01");
  const grid = page.getByRole("region", { name: "Messages per hour" });
  await expect(grid.getByText("2026-06-25 – 2026-07-01")).toBeVisible();
  await grid.getByRole("button", { name: "Previous week" }).click();
  await expect(page.getByLabel("Week ending")).toHaveValue("2026-06-24");
  await grid.getByRole("button", { name: "Next week" }).click();
  await expect(page.getByLabel("Week ending")).toHaveValue("2026-07-01");
  await grid.getByRole("link", { name: /2026-07-01 10:00 UTC:/ }).click();
  await expect(page).toHaveURL(/during=2026-07-01T10/);
  await expect(
    page.getByText("rate limiting work", { exact: true }),
  ).toBeVisible();
  await page.getByRole("button", { name: /Messages.*10:00 UTC/ }).click();
  await expect(page).not.toHaveURL(/during=/);
});

test("project details link recent files and a scoped artifact library", async ({
  page,
}) => {
  await page.goto("/sessions?project=%2Ftmp%2Ftest-project");
  await expect(
    page.getByRole("link", { name: /auth.go/ }).first(),
  ).toBeVisible();
  await page.getByRole("link", { name: "Project artifacts" }).click();
  await expect(page.getByRole("button", { name: "all kinds 0" })).toBeVisible();
  await page.goto("/sessions?project=%2FUsers%2Fdemo%2Fcode%2Fweb-app");
  await page.getByRole("link", { name: "Project artifacts" }).click();
  await expect(page).toHaveURL(/artifacts\?.*project=/);
  await expect(
    page.getByRole("button", { name: /Preview / }).first(),
  ).toBeVisible();
  await page.getByRole("link", { name: /Back to project/ }).click();
  await expect(page).toHaveURL(/sessions\?.*project=/);
});

test("Projects scopes the session stream without clearing other filters", async ({
  page,
}) => {
  await page.setViewportSize({ width: 1366, height: 840 });
  await page.goto("/workspaces");
  await expect(page.getByRole("heading", { name: "Projects" })).toBeVisible();
  const all = page.getByRole("button", { name: "All projects" });
  await expect(all).toHaveAttribute("aria-pressed", "true");
  await page.getByLabel("Filter by agent").selectOption("codex");
  await page.getByLabel("Filter by title").fill("profile");
  await expect(page).toHaveURL(/q=profile/);
  await page.getByLabel("Filter projects").fill("test-project");
  await page
    .getByRole("button", { name: /test-project/ })
    .first()
    .click();
  await expect(page).toHaveURL(/sessions\?.*project=/);
  await expect(
    page.getByText("No usage recorded", { exact: false }),
  ).toBeVisible();
  await expect(page.getByLabel("Filter by title")).toHaveValue("profile");
  await expect(page.getByLabel("Filter by agent")).toHaveValue("codex");
  await all.click();
  await expect(page).not.toHaveURL(/project=/);
  await expect(
    page.getByText("profile-login-performance", { exact: true }),
  ).toBeVisible();
  await expect(page.getByLabel("Filter by title")).toHaveValue("profile");
});

test("project sidebar remembers visibility without changing the session filter", async ({
  page,
}) => {
  await page.setViewportSize({ width: 1366, height: 840 });
  await page.goto("/sessions?agent=codex");
  const picker = page.getByLabel("Filter projects");
  await expect(picker).toBeVisible();
  await page.getByRole("button", { name: "Hide project sidebar" }).click();
  await expect(picker).toBeHidden();
  await page.reload();
  await expect(page.getByLabel("Filter by agent")).toHaveValue("codex");
  await expect(picker).toBeHidden();
  await page.getByRole("button", { name: "Show project sidebar" }).click();
  await expect(picker).toBeVisible();
});

test("project picker closes after selection on a phone", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/sessions");
  const picker = page.getByRole("button", { name: "Choose project" });
  await picker.click();
  const drawer = page.getByRole("dialog", { name: "Projects" });
  await expect(drawer).toBeVisible();
  await page.keyboard.press("ControlOrMeta+k");
  await expect(page.getByRole("dialog", { name: /palette/i })).toHaveCount(0);
  await page.keyboard.press("Escape");
  await expect(drawer).toBeHidden();
  await expect(picker).toBeFocused();
  await picker.click();
  await page
    .getByRole("button", { name: /demo\/api/ })
    .first()
    .click();
  await expect(picker).toHaveAttribute("aria-expanded", "false");
  await expect(page.getByText(/Project total/)).toBeVisible();
  await expect(page).toHaveURL(/project=/);
  await page.reload();
  await expect(page.getByText(/Project total/)).toBeVisible();
});

test("Find combines sources and opens the exact matching file call", async ({
  page,
}) => {
  await page.goto("/find?q=middleware");
  await expect(
    page.getByRole("button", { name: /^All results [1-9]/ }),
  ).toBeVisible();
  await expect(
    page.getByRole("button", { name: /^Messages [1-9]/ }),
  ).toBeVisible();
  await page.getByRole("button", { name: /^Files [1-9]/ }).click();
  await expect(page.getByLabel("Recorded call")).toContainText(/middleware/i);
  await page.getByRole("link", { name: "Open in Trace" }).click();
  await expect(page).toHaveURL(/tab=trace.*call=/);
  await expect(
    page.getByRole("region", { name: "Selected call" }),
  ).toContainText("middleware");
});

test("Find hides old matches while the query or project changes", async ({
  page,
}) => {
  await page.goto("/find?q=middleware");
  const preview = page.getByRole("region", { name: "Match preview" });
  await expect(preview).toBeVisible();
  await page.getByLabel("Search archive").fill("-bench");
  expect(await preview.count()).toBe(0);
  await expect(preview).toContainText("-bench");
  await expect(page.getByText("1 match", { exact: true })).toBeVisible();
  await page.getByLabel("Project path").fill("no-such-project");
  expect(await preview.count()).toBe(0);
  await expect(page.getByText("No matches in this scope.")).toBeVisible();
});

test("keyboard selection follows a stacked inspector and returns to the row", async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/find?q=middleware&kind=file");
  const row = page.getByRole("button", { name: /file · .*middleware/i }).nth(1);
  await row.press("Enter");
  const preview = page.getByRole("region", { name: "Match preview" });
  await expect(preview).toBeFocused();
  await page.keyboard.press("Tab");
  await expect(
    preview.getByRole("link", { name: "Open in Trace" }),
  ).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(row).toBeFocused();
  await expect(row).toHaveAttribute("aria-pressed", "true");
});

test("archive finder previews a match and opens its source", async ({
  page,
}) => {
  await page.goto("/find");
  await page
    .getByRole("searchbox", { name: "Search archive" })
    .fill("middleware");
  const preview = page.getByRole("region", { name: "Match preview" });
  await expect(preview.locator("mark").first()).toBeVisible();
  await preview.getByRole("link", { name: "Open source" }).click();
  await expect(page).toHaveURL(/\/(sessions|artifacts)\//);
});

test("a failed edit is identified as an attempt in the trace and file history", async ({
  page,
}) => {
  const pi = "/sessions/pi/9f8e7d6c-1111-2222-3333-444455556666";
  await page.goto(pi);
  await page.getByRole("button", { name: "Next failed call" }).click();
  const failed = page.getByRole("button", { name: /^edit .*Failed/i });
  await expect(failed).toHaveAttribute("aria-expanded", "true");
  await expect(failed).toBeInViewport();
  await expect(
    failed.locator("..").getByText("oldText not found", { exact: true }),
  ).toBeVisible();
  await page.goto(pi + "?tab=trace");
  const failure = page.getByRole("button", { name: "Next failure" });
  await expect(failure).toBeVisible();
  await failure.click();
  const call = page.getByRole("region", { name: "Selected call" });
  await expect(call).toContainText("oldText not found");
  await page.goto(pi + "?tab=files");
  await expect(page.getByText("1 failed attempt")).toBeVisible();
});

test("Commands scrolls the page and keeps the selected run in view", async ({
  page,
}) => {
  await page.setViewportSize({ width: 1366, height: 480 });
  await page.goto("/commands");
  const history = page.getByRole("region", { name: "Run history" });
  await expect(
    history.getByRole("link", { name: "Replay" }).first(),
  ).toBeVisible();
  const command = page.getByRole("button", { name: /-bench/ }).first();
  await command.hover();
  await page.mouse.wheel(0, 350);
  await expect
    .poll(() => page.evaluate(() => window.scrollY))
    .toBeGreaterThan(0);
  await expect(
    history.getByText("Run history", { exact: false }).first(),
  ).toBeInViewport();
});

test("command groups expose runs without losing the original history", async ({
  page,
}) => {
  await page.goto("/commands");
  const history = page.getByRole("region", { name: "Run history" });
  await expect(
    history.getByRole("link", { name: "Replay" }).first(),
  ).toHaveAttribute("href", /tab=replay.*call=/);
  await page.getByRole("searchbox", { name: "Filter commands" }).fill("-bench");
  await expect(history).toContainText("-bench");
  await expect(
    history.getByRole("link", { name: /Inspect in Trace/ }).first(),
  ).toHaveAttribute("href", /tab=trace.*call=/);
  await page.getByRole("button", { name: "Show all runs" }).click();
  await expect(page.locator("ul li pre").first()).toContainText("-bench");
  await page.getByRole("button", { name: "Group exact matches" }).click();
  await history
    .getByRole("link", { name: /Inspect in Trace/ })
    .first()
    .click();
  await expect(page).toHaveURL(/sessions\/.*tab=trace/);
});

test("a long artifact preview scrolls with the page", async ({ page }) => {
  await page.setViewportSize({ width: 1366, height: 480 });
  await page.goto("/artifacts?kind=plan");
  await page
    .getByRole("button", { name: /^Preview .*auth-system-plan/ })
    .click();
  const preview = page.getByRole("region", { name: "Artifact preview" });
  await expect(preview.getByRole("link", { name: "raw" })).toBeVisible();
  expect(
    await preview.evaluate((e) => e.scrollHeight - e.clientHeight),
  ).toBeLessThanOrEqual(1);
  await expect(preview.getByRole("table").first()).toBeVisible();
  for (const width of [1024, 390, 320]) {
    await page.setViewportSize({ width, height: 840 });
    expect(
      await preview.evaluate((e) => e.scrollWidth - e.clientWidth),
    ).toBeLessThanOrEqual(1);
  }
});

test("preview an indexed artifact without leaving the library", async ({
  page,
}) => {
  await page.goto("/artifacts");
  const previews = page.getByRole("button", { name: /^Preview / });
  const before = await previews.nth(1).boundingBox();
  await previews.first().click();
  await expect(previews.first()).toHaveAttribute("aria-pressed", "true");
  expect(await previews.nth(1).boundingBox()).toEqual(before);
  const preview = page.getByRole("region", { name: "Artifact preview" });
  await expect(preview.getByRole("link", { name: "raw" })).toBeVisible();
  await expect(page).toHaveURL(/\/artifacts$/);
});
