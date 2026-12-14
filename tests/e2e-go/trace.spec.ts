import { test, expect } from "@playwright/test";

const session = "/sessions/claude-code/11111111-aaaa-bbbb-cccc-111111111111";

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

test("chronological edits and request samples link to their source messages", async ({
  page,
}) => {
  await page.goto(session + "?tab=files");
  await page.getByRole("button", { name: "Change history" }).click();
  const changes = page.getByRole("region", { name: "Change history" });
  await expect(
    changes.locator("diffs-container [data-line]").first(),
  ).toBeVisible();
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
  await page
    .getByRole("button", { name: "Open request in transcript" })
    .click();
  await expect(page).toHaveURL(/seq=\d+/);
});

test("overview links to activity, usage separates pricing sources and comparison links to traces", async ({
  page,
}) => {
  await page.goto("/");
  await expect(
    page.getByRole("link", { name: "Open live monitor" }),
  ).toHaveAttribute("href", "/live");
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

test("project drilldown and live monitor open archive sessions", async ({
  page,
}) => {
  await page.goto("/workspaces");
  await expect(page.getByRole("heading", { name: "Projects" })).toBeVisible();
  await page
    .getByRole("button", { name: /test-project/ })
    .first()
    .click();
  await expect(
    page.getByRole("link", { name: /All sessions in .*test-project/ }),
  ).toBeVisible();
  await page.getByRole("link", { name: /All sessions in/ }).click();
  await expect(page).toHaveURL(/sessions\?.*project=/);
  await page.goto("/live");
  await expect(
    page.getByRole("heading", { name: "Live monitor" }),
  ).toBeVisible();
  await expect(
    page.getByRole("link", { name: /Latest message/ }),
  ).toBeVisible();
  await page.getByRole("link", { name: "Open transcript" }).click();
  await expect(page.getByRole("tab", { name: "transcript" })).toHaveAttribute(
    "aria-selected",
    "true",
  );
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
  await page.goto(pi + "?tab=trace");
  const failure = page.getByRole("button", { name: "Next failure" });
  await expect(failure).toBeVisible();
  await failure.click();
  const call = page.getByRole("region", { name: "Selected call" });
  await expect(call).toContainText("oldText not found");
  await page.goto(pi + "?tab=files");
  await expect(page.getByText("1 failed attempt")).toBeVisible();
});

test("command groups expose runs without losing the original history", async ({
  page,
}) => {
  await page.goto("/commands");
  await page.getByRole("button", { name: "Group exact matches" }).click();
  const history = page.getByRole("region", { name: "Run history" });
  await expect(history.getByRole("link").first()).toBeVisible();
  await history.getByRole("link").first().click();
  await expect(page).toHaveURL(/sessions\/.*tab=trace/);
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
