import { test, expect } from "@playwright/test";

// Session 44444444 carries a synthetic workflow fixture: snapshot with
// Build/Check phases, a journal with a replacement attempt (check:x was
// started twice under different agent ids), and two metadata sources.
const session = "44444444-aaaa-bbbb-cccc-444444444444";

test.describe("workflows tab", () => {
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
    // Raw evidence opens a lazy full=true fetch.
    await page.getByRole("button", { name: "raw" }).first().click();
    await expect(page.getByText(/"type":\s*"started"/)).toBeVisible();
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
