import { test, expect } from "@playwright/test";

// Browsing coverage for the unified artifact pages that replaced the v1
// per-sidecar browsers (plans, todos, snapshots, memories, …).

test.describe("browse artifacts", () => {
  test("lists artifacts and can view one", async ({ page }) => {
    await page.goto("/artifacts");
    await expect(
      page.getByRole("heading", { name: "Artifacts" }),
    ).toBeVisible();

    await page.locator("ul li a").first().click();
    await expect(page).toHaveURL(/\/artifacts\//);
    // Detail header shows an agent chip and a human-readable size.
    await expect(page.getByText(/\d+(?:\.\d+)? (?:B|KB|MB)/)).toBeVisible();
  });

  test("kind filter narrows the list to plans", async ({ page }) => {
    await page.goto("/artifacts");
    await page.getByRole("button", { name: /^plan\b/ }).click();

    // The kind is a group heading now, not a badge repeated on every row.
    await expect(page.getByRole("heading", { name: /^plan/ })).toBeVisible();
    await expect(page.locator("section ul li a").first()).toBeVisible();
  });

  test("memory cross-links resolve to sibling artifacts", async ({ page }) => {
    // Memory files link to siblings with relative markdown links; the
    // artifact name carries a directory prefix the bare href loses, so
    // the app must resolve clicks against the current artifact's prefix.
    await page.goto(
      "/artifacts/claude-code/memory/" +
        encodeURIComponent("test-project/MEMORY.md"),
    );
    await page.getByRole("link", { name: "conventions" }).click();
    await expect(page).toHaveURL(/memory\/test-project%2Fconventions\.md/);
    await expect(
      page.getByRole("heading", { name: "Coding Conventions" }),
    ).toBeVisible();
  });

  test("a plan renders as prose, not raw markdown", async ({ page }) => {
    await page.goto("/artifacts");
    await page.getByRole("button", { name: /^plan\b/ }).click();
    await page.locator("ul li a").first().click();

    // Markdown artifacts render via the server-side goldmark hook.
    await expect(page.locator("[class*=prose]")).toBeVisible();
  });
});

test.describe("browse sessions", () => {
  test("filter narrows the session stream", async ({ page }) => {
    await page.goto("/sessions");
    const rows = page.locator("ul li a");
    await expect(rows.first()).toBeVisible();

    await page.getByPlaceholder("Filter by title…").fill("zzz-no-such-title");
    await expect(rows.first()).toBeHidden();
  });

  test("session detail links back from an artifact", async ({ page }) => {
    // Artifacts linked to sessions expose session chips that navigate to
    // the session page (session-centric model: artifacts attach to
    // sessions, not directories).
    await page.goto("/artifacts");
    await page.getByRole("button", { name: /^todo list\b/ }).click();
    await page.locator("ul li a").first().click();

    const chip = page.locator("a[href*='/sessions/']").first();
    await chip.click();
    await expect(page).toHaveURL(/\/sessions\//);
    await expect(page.getByRole("tab", { name: /transcript/ })).toBeVisible();
  });
});

test.describe("transcript deep-link paging", () => {
  const bigSession = "deadbeef-1111-2222-3333-444444444444";

  test("the transcript scrollbar seeks to a message by pointer and keyboard", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1366, height: 840 });
    await page.goto(`/sessions/claude-code/${bigSession}`);
    const rail = page.getByRole("slider", { name: "Transcript position" });
    await expect(rail).toBeVisible();
    await rail.click();
    await expect(page.locator("#seq-500")).toBeInViewport();
    await rail.press("Home");
    await expect(rail).toHaveValue("1");
    await expect(rail).toHaveAttribute(
      "aria-valuetext",
      /^1 of .* · Message #0/,
    );
    await expect(page.locator("#seq-0")).toBeInViewport();
  });

  test("newest first starts at the real tail and pages back to the oldest message", async ({
    page,
  }) => {
    await page.goto(`/sessions/claude-code/${bigSession}`);
    const rows = page.locator("ol > li[id^=seq-]");
    await expect(rows.first()).toHaveAttribute("id", "seq-0");
    const order = page.getByRole("combobox", { name: "Message order" });
    await order.selectOption({ label: "Newest first" });
    await expect(rows.first()).toHaveAttribute("id", "seq-1299");
    await expect(rows.nth(1)).toHaveAttribute("id", "seq-1298");
    // Scrolling into the last eight rows fetches the next page, which
    // removes the fallback button before a pointer click can land.
    const older = page.getByRole("button", { name: /Load older/ });
    await expect(older).toBeVisible();
    await page.evaluate(() =>
      window.scrollTo(0, document.documentElement.scrollHeight),
    );
    await expect(older).toHaveCount(0);
    await expect(
      page.getByText("1,300 messages", { exact: true }).first(),
    ).toBeVisible();
    await page.evaluate(() =>
      window.scrollTo(0, document.documentElement.scrollHeight),
    );
    await expect(page.locator("#seq-0")).toBeInViewport();
    await page.evaluate(() => window.scrollTo(0, 0));
    await order.selectOption({ label: "Oldest first" });
    await expect(rows.first()).toHaveAttribute("id", "seq-0");
  });

  test("backward pages tile without overlapping the anchor", async ({
    page,
  }) => {
    const transcriptRequests: string[] = [];
    page.on("request", (r) => {
      if (r.url().includes(`/${bigSession}/transcript`)) {
        transcriptRequests.push(r.url());
      }
    });

    // Deep link into the middle: the anchor sits 100 before the target.
    await page.goto(`/sessions/claude-code/${bigSession}?seq=500`);
    const target = page.locator("#seq-500").getByText("deep link message 500");
    await expect(target).toBeVisible();
    // Overscan can mount the target without actually positioning it on screen.
    await expect(target).toBeInViewport();

    // The anchored request covers from_seq=400 with a full page limit.
    expect(
      transcriptRequests.some(
        (u) => u.includes("from_seq=400") && u.includes("limit=1000"),
      ),
      `anchored request missing in ${transcriptRequests.join(", ")}`,
    ).toBeTruthy();

    // Scrolling to the top triggers the backward load. The page must be
    // bounded to the uncovered gap (0..399 → limit=400), NOT a fixed
    // 1000 that would re-cover 400..999 and duplicate seq keys.
    await page.evaluate(() => window.scrollTo(0, 0));
    await expect
      .poll(
        () =>
          transcriptRequests.some(
            (u) => u.includes("from_seq=0") && u.includes("limit=400"),
          ),
        {
          message: `gap-bounded backward request missing in ${transcriptRequests.join(", ")}`,
        },
      )
      .toBeTruthy();
    expect(
      transcriptRequests.some(
        (u) => u.includes("from_seq=0") && u.includes("limit=1000"),
      ),
      "backward request used a full page limit (overlap)",
    ).toBeFalsy();

    // No duplicate mounted rows: each rendered permalink seq is unique.
    const seqs = await page
      .locator("button[title='Copy link to this message']")
      .allTextContents();
    const unique = new Set(seqs);
    expect(unique.size, `duplicate mounted seqs among ${seqs.join(",")}`).toBe(
      seqs.length,
    );
  });
});

test("Talk keeps the conversation when a linked call is open", async ({
  page,
}) => {
  await page.goto(
    "/sessions/claude-code/11111111-aaaa-bbbb-cccc-111111111111?seq=4",
  );
  const call = page.getByRole("button", { name: /^Edit.*middleware\/auth.go/ });
  await expect(call).toBeVisible();
  await page.getByRole("radio", { name: "Talk" }).click();
  await expect(call).toHaveCount(0);
  await expect(
    page.locator("ol").getByText("Updated the middleware function signature."),
  ).toBeVisible();
  await expect(page.locator("ol [aria-expanded]")).toHaveCount(0);
  await page.getByRole("radio", { name: "Tools" }).click();
  await expect(call).toBeVisible();
  await expect(
    page.locator("ol").getByText("Updated the middleware function signature."),
  ).toHaveCount(0);
  await page.getByRole("radio", { name: "All", exact: true }).click();
  await page
    .getByLabel("Find in loaded transcript")
    .fill("handlers/refresh.go");
  await expect(
    page.getByRole("button", { name: /^Write.*handlers\/refresh.go/ }),
  ).toBeVisible();
  await expect(call).toHaveCount(0);
});

test.describe("lazy tool payloads", () => {
  const editSession = "11111111-aaaa-bbbb-cccc-111111111111";

  test("transcript loads chips only; excerpts arrive on expansion", async ({
    page,
  }) => {
    const toolRequests: string[] = [];
    page.on("request", (r) => {
      const u = r.url();
      if (u.includes(`/${editSession}/tools`)) toolRequests.push(u);
    });

    await page.goto(`/sessions/claude-code/${editSession}`);
    await expect(
      page.locator("button[title='Copy link to this message']").first(),
    ).toBeVisible();
    // Give any eager fetch a beat to fire before asserting it did not.
    await page.waitForTimeout(300);

    // The transcript triggers ONLY the compact chip projection — no full
    // tool list, no per-call detail, no eager page loop.
    expect(toolRequests.length).toBeGreaterThan(0);
    for (const u of toolRequests) {
      expect(
        u,
        `non-compact tools request before any tab/expansion: ${u}`,
      ).toContain("compact=1");
    }

    const edit = page.locator("#seq-4");
    const activity = edit.getByRole("button", { name: /1 call/ });
    await expect(
      edit.getByText("Updated the middleware function signature."),
    ).toBeVisible();
    await expect(
      edit.getByRole("button", { name: /Edit.*auth.go/ }),
    ).toHaveCount(0);
    await activity.click();
    await expect(activity).toBeFocused();
    await expect(activity).toHaveAttribute("aria-expanded", "true");
    // Expanding the Edit chip fetches exactly that call's detail and
    // renders the diff.
    await page.getByRole("button", { name: /Edit/ }).first().click();
    await expect
      .poll(() => toolRequests.some((u) => /\/tools\/\d+(\?|$)/.test(u)))
      .toBeTruthy();

    // Opening the Tools tab is what starts the full (excerpt-free) list.
    const before = toolRequests.length;
    await page.getByRole("tab", { name: /^tools/ }).click();
    await expect
      .poll(() =>
        toolRequests
          .slice(before)
          .some((u) => u.includes("limit=500") && !u.includes("compact")),
      )
      .toBeTruthy();
  });
});

// The Tools and Files tabs are DOM-windowed: a session's tool list pages
// to completion (the tabs show counts and group by file, so they need
// every row), and mounting all of them is what the windowing avoids. The
// rows still have to render, stay expandable, and keep their table
// semantics — a windowed grid is not a <table>, so the roles carry it.
test.describe("session tool tabs", () => {
  const editSession = "11111111-aaaa-bbbb-cccc-111111111111";

  test("trace steps through recorded calls and opens the issuing message", async ({
    page,
  }) => {
    await page.goto(`/sessions/claude-code/${editSession}?tab=trace`);
    const position = page.getByRole("slider", { name: "Tool call" });
    await expect(position).toHaveValue("1", { timeout: 5000 });
    await position.press("ArrowRight");
    await expect(position).toHaveValue("2");
    const inspector = page.getByRole("region", { name: "Selected call" });
    await expect(inspector).toContainText("Edit");
    await expect(
      inspector.locator("diffs-container [data-line]").first(),
    ).toBeVisible();
    const jump = inspector.getByRole("button", { name: /↗ #/ });
    const seq = (await jump.innerText()).split("#")[1];
    await jump.click();
    await expect(page.getByRole("tab", { name: /transcript/ })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    await expect(page).toHaveURL(new RegExp(`[?&]seq=${seq}(&|$)`));
  });

  test("session activity links to the full trace without loading each tool list", async ({
    page,
  }) => {
    const toolRequests: string[] = [];
    page.on("request", (r) => {
      if (r.url().includes("/tools")) toolRequests.push(r.url());
    });
    await page.goto("/sessions");
    const link = page.locator(`a[href*="${editSession}"][href*="tab=trace"]`);
    await expect(
      link.getByRole("img", {
        name: /file read, file edit, file write, shell, file write/,
      }),
    ).toBeVisible({ timeout: 3000 });
    expect(toolRequests).toEqual([]);
    await link.click();
    await expect(
      page.getByRole("slider", { name: "Tool call" }),
    ).toHaveAttribute("max", "5");
  });

  test("trace replay stops at the last recorded call", async ({ page }) => {
    await page.goto(`/sessions/claude-code/${editSession}?tab=trace`);
    const position = page.getByRole("slider", { name: "Tool call" });
    await position.press("End");
    await position.press("ArrowLeft");
    await page.getByRole("button", { name: "Play calls" }).click();
    await expect(position).toHaveValue("5");
    await expect(
      page.getByRole("button", { name: "Replay calls" }),
    ).toBeVisible();
  });

  test("tools tab renders windowed rows that still expand", async ({
    page,
  }) => {
    await page.goto(`/sessions/claude-code/${editSession}?tab=tools`);

    const grid = page.getByRole("table", { name: "Tool calls" });
    await expect(grid).toBeVisible();
    await expect(
      grid.getByRole("columnheader", { name: "tool" }),
    ).toBeVisible();

    const rows = grid.getByRole("row");
    // Header plus at least one call.
    await expect.poll(() => rows.count()).toBeGreaterThan(1);

    // The Edit call's row opens its diff in place.
    const editRow = rows.filter({ hasText: "Edit" }).first();
    await expect(editRow).toBeVisible();
    await editRow.click();
    await expect(
      page.locator("diffs-container [data-line]").first(),
    ).toBeVisible();
  });

  test("files tab lists touched files and opens their changes", async ({
    page,
  }) => {
    await page.goto(`/sessions/claude-code/${editSession}?tab=files`);
    // Rows show an edit/write tally; opening one reveals its changes. The
    // tally is pluralised, so a single change reads "1 edit".
    const row = page
      .locator("li")
      .filter({ hasText: /\d+ (edit|write)s?/ })
      .first();
    await expect(row).toBeVisible();
    await row.click();
    await expect(
      page.getByRole("button", { name: /↗ #/ }).first(),
    ).toBeVisible();
  });

  test("commands tab renders its windowed rows", async ({ page }) => {
    await page.goto(
      "/sessions/claude-code/22222222-aaaa-bbbb-cccc-222222222222?tab=commands",
    );
    // Highlighting splits the command into spans, so match the row rather
    // than a contiguous text node.
    await expect(
      page.locator("li").filter({ hasText: "go test" }).first(),
    ).toBeVisible();
  });
});
