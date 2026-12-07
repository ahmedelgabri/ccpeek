import { test, expect } from "@playwright/test";
import type { WorkflowDetail } from "../../ui/src/api";

// Session 44444444 carries a synthetic workflow fixture: snapshot with
// Build/Check phases, a journal with a replacement attempt (check:x was
// started twice under different agent ids), and two metadata sources.
const session = "44444444-aaaa-bbbb-cccc-444444444444";

test.describe("workflows tab", () => {
  for (const timestamp of [
    9_223_372_036_854_775_807, -9_223_372_036_854_775_808,
  ]) {
    test(`renders out-of-range timestamps as unknown (${timestamp})`, async ({
      page,
    }) => {
      const errors: string[] = [];
      page.on("pageerror", (error) => errors.push(error.message));
      await page.route("**/workflows/wf_e2edemo01*", async (route) => {
        const response = await route.fetch();
        const body = await response.json();
        const detail: WorkflowDetail = body.data;
        for (const attempt of detail.attempts ?? []) {
          attempt.startedAt = timestamp;
          attempt.lastProgressAt = timestamp;
        }
        await route.fulfill({ response, json: body });
      });
      await page.goto(
        `/sessions/claude-code/${session}?tab=workflows&run=wf_e2edemo01&attempt=a0e2e000000001`,
      );
      await expect(page.getByText("attempt a0e2e000000001")).toBeVisible();
      await expect(
        page.getByText(/started unknown → last progress unknown/),
      ).toBeVisible();
      await expect(
        page.getByRole("link", { name: /open transcript/ }),
      ).toBeVisible();
      expect(errors).toEqual([]);
    });
  }

  test("lists the run with declared phases and attempts", async ({ page }) => {
    await page.goto(`/sessions/claude-code/${session}?tab=workflows`);
    await expect(
      page.getByRole("tab", { name: /workflows/ }),
    ).toBeVisible();
    await expect(page.getByText("demo-pipeline")).toBeVisible();
    // The recorded summary leads the run row and header.
    await expect(
      page.getByText("Synthetic two-phase pipeline for e2e coverage").first(),
    ).toBeVisible();
    await expect(page.getByText("Build", { exact: true })).toBeVisible();
    await expect(page.getByText("Check", { exact: true })).toBeVisible();
    // The replaced attempt is retained alongside the replacement.
    await expect(page.getByText("a0e2e000000003")).toBeVisible();
    await expect(
      page.getByRole("button", { name: /a0e2e000000002/ }),
    ).toBeVisible();
  });

  test("selects an attempt and shows its journal evidence", async ({
    page,
  }) => {
    await page.goto(`/sessions/claude-code/${session}?tab=workflows`);
    await page.getByRole("button", { name: /a0e2e000000002/ }).click();
    await expect(page).toHaveURL(/attempt=a0e2e000000002/);
    // Journal sequence for the attempt: started then result for check:x.
    await expect(page.getByText("attempt a0e2e000000002")).toBeVisible();
    await expect(page.getByText("check:x").first()).toBeVisible();
    // Raw evidence opens a lazy full=true fetch of exactly that record,
    // identified by (source, ordinal).
    await page.getByRole("button", { name: "raw" }).first().click();
    await expect(page.getByText(/source \d+ · record \d+ · native JSON/)).toBeVisible();
    await expect(page.getByText(/"type":\s*"started"/)).toBeVisible();
  });

  test("long transcript messages fold behind see more", async ({ page }) => {
    await page.goto(`/sessions/claude-code/agent-a0e2e000000001`);
    const more = page.getByRole("button", { name: "see more" });
    await expect(more).toBeVisible();
    await expect(more).toHaveAttribute("aria-expanded", "false");
    await more.click();
    const less = page.getByRole("button", { name: "see less" });
    await expect(less).toHaveAttribute("aria-expanded", "true");
    await expect(page.getByText("Synthetic closing marker")).toBeInViewport();
    await less.click();
    await expect(page.getByRole("button", { name: "see more" })).toBeVisible();
    // A find match is never hidden behind the fold.
    await page.getByPlaceholder(/find in transcript/i).fill("closing marker");
    await expect(page.getByRole("button", { name: "see more" })).toHaveCount(0);
  });

  test("pins the resolved run into the URL", async ({ page }) => {
    await page.goto(`/sessions/claude-code/${session}?tab=workflows`);
    // Without a pinned run, a live reorder would switch runs under the reader.
    await expect(page).toHaveURL(/run=wf_e2edemo01/);
  });

  test("invalid selections show explicit unavailable states", async ({
    page,
  }) => {
    await page.goto(
      `/sessions/claude-code/${session}?tab=workflows&run=wf_missing`,
    );
    await expect(
      page.getByText(/is not in this session's archive/),
    ).toBeVisible();
    // The old URL must not silently render another run.
    await expect(page.getByText("demo-pipeline")).toHaveCount(0);

    await page.goto(
      `/sessions/claude-code/${session}?tab=workflows&run=wf_e2edemo01&attempt=a0nope`,
    );
    await expect(page.getByText(/is not recorded in this run/)).toBeVisible();
    await page.getByRole("button", { name: "clear selection" }).click();
    await expect(page).not.toHaveURL(/attempt=/);
  });

  test("deep links land on the selected run and attempt", async ({
    page,
  }) => {
    await page.goto(
      `/sessions/claude-code/${session}?tab=workflows&run=wf_e2edemo01&attempt=a0e2e000000001`,
    );
    await expect(page.getByText("attempt a0e2e000000001")).toBeVisible();
    // The attempt transcript deep link points at the agent session.
    await expect(
      page.getByRole("link", { name: /open transcript/ }),
    ).toHaveAttribute("href", /agent-a0e2e000000001/);
    // Snapshot-recorded timing surfaces on the attempt panel.
    await expect(page.getByText(/started .*recorded/)).toBeVisible();
  });
});
