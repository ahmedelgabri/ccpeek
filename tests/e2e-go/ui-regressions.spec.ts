import { readFile } from "node:fs/promises";
import { test, expect } from "@playwright/test";
import { selectRecentDays } from "./timeline";
import { fmtTokens, fmtCount } from "../../ui/src/api";

test("large totals use millions, billions and trillions without rounding to 1000M", () => {
  expect(fmtTokens(12_500_000)).toBe("12.5M");
  expect(fmtTokens(999_999_999)).toBe("1.0B");
  expect(fmtTokens(3_200_000_000_000)).toBe("3.2T");
  expect(fmtCount(2_500_000_000)).toBe("2.5B");
});

// Regression cover for the UI/UX pass. Each test pins a defect that
// shipped and was found by looking at the running app rather than by
// reading it — the kind type checks and unit tests cannot see.

const parseUSD = (s: string) => {
  const m = s.match(/\$([0-9.]+)/);
  return m ? Number(m[1]) : 0;
};

test.describe("layout", () => {
  test("wide reports can scroll to the final column without moving the page", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 320, height: 844 });
    for (const route of ["/", "/insights", "/insights?tab=timing", "/usage"]) {
      await page.goto(route);
      const table = page.getByRole("table").first();
      const last = table.locator("tbody tr:first-child td:last-child").first();
      await table.getByRole("cell").first().hover();
      await page.mouse.wheel(1200, 0);
      await expect(last, route).toBeInViewport({ ratio: 0.99 });
      expect(await page.evaluate(() => window.scrollX)).toBe(0);
    }
  });

  // The Overview's session titles sat in a flex row with `truncate` but no
  // `min-w-0`, so they kept their full intrinsic width and pushed the
  // document's min-content out to ~1222px. Every viewport narrower than
  // `xl` got a horizontal scrollbar: 428px of overflow at 1024, 854px at
  // 390. It was the landing page.
  for (const [width, height, name] of [
    [390, 844, "phone"],
    [768, 900, "tablet"],
    [1024, 800, "laptop"],
    [1440, 900, "desktop"],
  ] as const) {
    test(`no horizontal overflow at ${name} (${width}px)`, async ({ page }) => {
      await page.setViewportSize({ width, height });
      for (const route of [
        "/",
        "/sessions",
        "/usage",
        "/commands",
        "/workspaces",
        "/find?q=middleware",
        "/artifacts",
        "/insights",
        "/scan",
        "/compare",
        "/sessions/claude-code/11111111-aaaa-bbbb-cccc-111111111111?tab=replay",
      ]) {
        await page.goto(route);
        // Let the queries land — overflow only appears once rows render.
        await expect(page.locator("h1").first()).toBeVisible();
        await page.waitForTimeout(500);
        const overflow = await page.evaluate(() => {
          const de = document.documentElement;
          return de.scrollWidth - de.clientWidth;
        });
        expect(
          overflow,
          `${route} overflows at ${width}px`,
        ).toBeLessThanOrEqual(2);
      }
    });
  }
});

test("all usage grouping controls fit inside the panel on a small phone", async ({
  page,
}) => {
  await page.setViewportSize({ width: 320, height: 844 });
  await page.goto("/usage");
  const groups = page.getByRole("radiogroup", { name: "Group usage by" });
  await groups.evaluate((e) => e.scrollIntoView({ block: "center" }));
  await expect(groups.getByRole("radio", { name: "day" })).toBeInViewport({
    ratio: 0.99,
  });
  await expect(groups.getByRole("radio", { name: "blocks" })).toBeInViewport({
    ratio: 0.99,
  });
});

test("sorting usage keeps the report columns in place", async ({ page }) => {
  await page.setViewportSize({ width: 1366, height: 840 });
  for (const group of ["agent", "blocks"]) {
    await page.goto("/usage?group=" + group);
    const table = page.getByRole("table");
    const tokens = table.getByRole("columnheader", { name: "tokens" });
    await expect(tokens).toBeVisible();
    const widths = () =>
      table
        .getByRole("columnheader")
        .evaluateAll((cells) =>
          cells.map((c) => c.getBoundingClientRect().width),
        );
    const before = await widths();
    for (const order of ["descending", "ascending"]) {
      await tokens.getByRole("button").click();
      await expect(tokens).toHaveAttribute("aria-sort", order);
      expect(await widths()).toEqual(before);
    }
  }
});

test.describe("figures tell the truth", () => {
  // fmtCost printed four decimals below $1, so a zero-cost session — the
  // overwhelming majority in any corpus — rendered "$0.0000": false
  // precision, repeated down a whole column.
  test("zero cost reads as absent, not as $0.0000", async ({ page }) => {
    await page.goto("/sessions");
    await expect(page.locator("ul li a").first()).toBeVisible();
    expect(await page.locator("body").innerText()).not.toContain("$0.0000");
  });

  // The usage header total came from the rollup query, which is disabled
  // on the blocks view but keeps its placeholder data — so the headline
  // showed the previous grouping's sum above a table that added up to
  // something else entirely.
  test("the usage total matches the rows on screen", async ({ page }) => {
    await page.goto("/usage");
    await page.getByRole("radio", { name: "blocks" }).click();
    await expect(
      page
        .locator("table tbody tr")
        .first()
        .or(page.getByText("No usage recorded yet.")),
    ).toBeVisible();

    const rows = page.locator("table tbody tr");
    const n = await rows.count();
    test.skip(n === 0, "fixture corpus has no rolling-window usage");

    // Sub-cent rows render as "<$0.01", which is a bound and not a value,
    // so the row total is an interval. That is wide enough to keep the
    // test honest and still far narrower than the bug it pins: the stale
    // header was $0.074 against a $0.044 table.
    let low = 0;
    let high = 0;
    for (let i = 0; i < n; i++) {
      // Columns: window | sessions | tokens | cost | token share
      const cell = await rows.nth(i).locator("td").nth(3).innerText();
      if (cell.includes("<$")) high += 0.01;
      else {
        low += parseUSD(cell);
        high += parseUSD(cell);
      }
    }
    // The headline figure lives beside the page heading.
    const header = await page
      .locator("h1")
      .first()
      .locator("xpath=..")
      .innerText();
    const shown = parseUSD(header);
    expect(shown).toBeGreaterThanOrEqual(low - 0.005);
    expect(shown).toBeLessThanOrEqual(high + 0.005);
  });
});

test("date presets support keyboard selection and custom bounds", async ({
  page,
}) => {
  await page.clock.setFixedTime(new Date("2026-07-14T12:00:00Z"));
  await page.goto("/usage");
  const dates = page.getByRole("radiogroup", { name: "Date range preset" });
  await dates.getByRole("radio", { name: "all" }).press("Home");
  await expect(dates.getByRole("radio", { name: "7d" })).toBeFocused();
  await page.keyboard.press("ArrowRight");
  await expect(page).toHaveURL(/since=2026-07-01.*until=2026-07-14/);
  await page.keyboard.press("End");
  await expect(page.getByLabel("From date")).toHaveValue("2026-07-01");
  await page.getByLabel("From date").fill("2026-06-10");
  await expect(page).toHaveURL(/since=2026-06-10/);
  await dates.getByTitle("Custom date range").click();
  await expect(page).toHaveURL("/usage");
});

test.describe("cost provenance", () => {
  // The Usage cost chart and the Insights effort chart are one component;
  // both must behave the same.
  for (const [name, url] of [
    ["usage", "/usage"],
    ["effort", "/insights?tab=effort"],
  ]) {
    test(`${name} chart drag-selects a range and only then offers reset`, async ({
      page,
    }) => {
      await page.goto(url);
      const reset = page.getByRole("button", { name: "Reset chart zoom" });
      await expect(reset).toHaveCount(0);

      const table = page.locator("table tbody").first();
      await expect(table).toBeVisible();
      const claude = table.getByRole("img", { name: "claude-code" });
      if (name === "effort") await expect(claude.first()).toBeVisible();
      const original = await table.innerText();
      const box = await selectRecentDays(page);
      await expect(table).toBeVisible();
      await expect(table).not.toHaveText(original, { useInnerText: true });
      if (name === "usage") {
        await expect(table).toContainText("2026-07-05");
        await expect(table).not.toContainText("2025-07-06");
        await expect(
          page.getByRole("region", { name: "Cost sources" }),
        ).not.toContainText("unpriced");
        const [download] = await Promise.all([
          page.waitForEvent("download"),
          page.getByRole("button", { name: "export CSV" }).click(),
        ]);
        const csv = await readFile(await download.path(), "utf8");
        expect(csv).toContain("2026-07-05");
        expect(csv).not.toContain("2025-07-06");
        await expect(page.getByRole("status")).toContainText("2026-07-05 UTC");
      } else {
        await expect(
          table.getByRole("img", { name: "codex" }).first(),
        ).toBeVisible();
        await expect(claude).toHaveCount(0);
      }
      // Redrawing the chart must not reset the UTC window or its table.
      const filtered = await table.innerText();
      const range = await page.getByRole("status").innerText();
      await page.emulateMedia({ colorScheme: "dark" });
      await expect(page.getByRole("status")).toHaveText(range);
      await expect(table).toHaveText(filtered, { useInnerText: true });

      // The canvas must also stay zoomed: the same drag now narrows it further.
      await selectRecentDays(page);
      await expect(page.getByRole("status")).not.toHaveText(range);
      await expect(table).toHaveText(filtered, { useInnerText: true });
      const resetBox = await reset.boundingBox();
      expect(resetBox).not.toBeNull();
      if (resetBox) {
        expect(resetBox.x).toBeGreaterThan(box.x + box.width - 40);
        expect(resetBox.y).toBeLessThan(box.y + 36);
      }
      await reset.click();
      await expect(reset).toHaveCount(0);
      await expect(table).toHaveText(original, { useInnerText: true });
    });
  }

  test("uses one automatic cost path", async ({ page }) => {
    await page.goto("/usage");
    await expect(
      page.getByRole("radiogroup", { name: "Cost provenance" }),
    ).toHaveCount(0);
  });

  test("Usage uses the same agent colors in the daily legend and table", async ({
    page,
  }) => {
    await page.goto("/usage?group=agent&since=2026-07-01");
    const legend = page.getByRole("group", { name: "Daily cost by agent" });
    const key = legend.getByRole("button", { name: "antigravity" });
    await expect(key).toBeVisible();
    const row = page.getByRole("link", { name: "antigravity", exact: true });
    await expect(row).toHaveText("");
    await expect(row).toHaveCSS(
      "color",
      await key.evaluate((el) => getComputedStyle(el).color),
    );
    await expect(legend).toContainText("Daily cost · USD");
    await key.click();
    await expect(key).toHaveAttribute("aria-pressed", "false");
    await expect(row).toBeVisible();
    await key.click();
    await expect(key).toHaveAttribute("aria-pressed", "true");
  });

  test("timeline CSV names incomplete-cost columns explicitly", async ({
    page,
  }) => {
    await page.goto("/usage");
    const exportButton = page.getByRole("button", { name: "export CSV" });
    await expect(exportButton).toBeVisible();
    const [download] = await Promise.all([
      page.waitForEvent("download"),
      exportButton.click(),
    ]);
    const path = await download.path();
    expect(path).not.toBeNull();
    const csv = await readFile(path, "utf8");
    const header = csv.slice(0, csv.indexOf("\n"));
    expect(header).toContain("_has_incomplete_cost");
    expect(header).not.toContain("_has_unpriced");
  });
});

test.describe("accessibility", () => {
  // The session facets were a row of styled <button>s announcing
  // themselves as unrelated buttons; they are one tablist.
  test("session facets are a tablist", async ({ page }) => {
    await page.goto("/sessions");
    await page.locator("ul li a").first().click();
    await expect(page.getByRole("tab").first()).toBeVisible();
    await expect(page.getByRole("tab", { name: /transcript/ })).toHaveAttribute(
      "aria-selected",
      "true",
    );
  });

  test("Overall changes the calendar year without filtering archive totals", async ({
    page,
  }) => {
    await page.goto("/");
    const year = page.getByRole("combobox", { name: "Activity year" });
    await expect(year).toHaveValue("2026");
    await page.setViewportSize({ width: 390, height: 844 });
    const calendar = page.getByRole("group", {
      name: "Daily session activity, 2026",
    });
    await expect(calendar.getByText("Dec")).toBeInViewport();
    const totals = page.getByRole("region", { name: "All-time totals" });
    const before = await totals.innerText();
    await page.getByRole("button", { name: "Previous year" }).click();
    await expect(year).toHaveValue("2025");
    await expect(
      page.getByRole("link", { name: /^2025-06-10:/ }),
    ).toBeVisible();
    await expect(page.getByRole("link", { name: /^2026-07-/ })).toHaveCount(0);
    expect(await totals.innerText()).toBe(before);
    await page.reload();
    await expect(year).toHaveValue("2025");
    await page.getByRole("button", { name: "Next year" }).click();
    await expect(year).toHaveValue("2026");
    await expect(
      page.getByRole("button", { name: "Next year" }),
    ).toBeDisabled();
  });

  // The heatmap once had mouse-only cells: its figures were unreachable
  // by keyboard and invisible to a screen reader. Active days are links to
  // that day's sessions, which is both the fix and the obvious gesture.
  test("active heatmap days are links to that day", async ({ page }) => {
    await page.goto("/");
    const day = page.locator("svg a[href*='/sessions']").first();
    await expect(day).toBeVisible();
    await expect(day).toHaveAttribute("aria-label", /\d{4}-\d{2}-\d{2}:/);
    await day.click();
    await expect(page).toHaveURL(/\/sessions\?.*since=/);
  });

  // There was no focus-visible rule anywhere in the app: keyboard users
  // got whatever the UA happened to draw, off-palette and ignoring each
  // control's radius.
  test("keyboard focus draws the accent ring", async ({ page }) => {
    await page.goto("/sessions");
    await expect(page.locator("h1").first()).toBeVisible();
    await page.keyboard.press("Tab");
    // The ring fades in on elements carrying transition-colors.
    await page.waitForTimeout(400);
    const ring = await page.evaluate(() => {
      const s = getComputedStyle(document.activeElement!);
      return {
        width: s.outlineWidth,
        style: s.outlineStyle,
        color: s.outlineColor,
      };
    });
    expect(ring.style).toBe("solid");
    expect(ring.width).toBe("2px");
    // --color-accent resolves per scheme; the run's scheme is not pinned.
    expect(["rgb(113, 228, 191)", "rgb(0, 107, 85)"]).toContain(ring.color);
  });
});

test("main navigation keeps full labels when pressing [", async ({ page }) => {
  await page.goto("/");
  const aside = page.locator("aside");
  const projects = aside.getByRole("link", { name: "Projects" });
  await expect(projects).toHaveText("Projects");
  await page.keyboard.press("[");
  await expect(projects).toHaveText("Projects");
  await expect(
    aside.getByRole("button", { name: /(?:Collapse|Expand) sidebar/ }),
  ).toHaveCount(0);
  await projects.click();
  await expect(page).toHaveURL(/\/sessions/);
});
