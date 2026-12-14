import { test, expect, type Page } from "@playwright/test";

async function holdRequest(page: Page, pattern: string) {
  let resume: () => void;
  const wait = new Promise<void>((resolve) => {
    resume = resolve;
  });
  await page.route(pattern, async (route) => {
    await wait;
    await route.continue();
  });
  return () => resume();
}

test("Overview starts all dashboard reads before the app bundle runs and reuses them", async ({
  page,
}) => {
  await page.addInitScript(() => {
    const observer = new MutationObserver(() => {
      if (!document.querySelector("h1")) return;
      observer.disconnect();
      document.documentElement.dataset.firstOverview =
        document.body.textContent?.includes("Loading") ? "partial" : "ready";
    });
    observer.observe(document, { childList: true, subtree: true });
  });
  const expected = ["/api/v1/sessions", "/api/v1/stats", "/api/v1/usage"];
  const reads: string[] = [];
  page.on("response", (response) => {
    const { pathname } = new URL(response.url());
    if (response.ok() && expected.includes(pathname)) reads.push(pathname);
  });
  const resume = await holdRequest(page, "**/assets/index-*.js");
  try {
    await page.goto("/", { waitUntil: "commit" });
    await expect.poll(() => reads).toEqual(expect.arrayContaining(expected));
  } finally {
    resume();
  }
  await expect(
    page.getByText("Tool calls by kind", { exact: true }),
  ).toBeVisible();
  await expect(
    page.getByText("profile-login-performance", { exact: true }),
  ).toBeVisible();
  await expect(
    page.getByText("Workspaces by cost", { exact: true }),
  ).toBeVisible();
  expect(reads).toHaveLength(expected.length);
  expect(await page.locator("html").getAttribute("data-first-overview")).toBe(
    "ready",
  );
});

for (const [path, heading, endpoint] of [
  ["/sessions", "Projects", "health"],
  ["/", "Overview", "stats"],
]) {
  test(`${heading} shows sessions before ${endpoint} responds`, async ({
    page,
  }) => {
    const resume = await holdRequest(page, `**/api/v1/${endpoint}`);
    try {
      await page.goto(path);
      await expect(
        page.getByRole("heading", { name: heading, exact: true }),
      ).toBeVisible();
      await expect(
        page.getByText("profile-login-performance", { exact: true }),
      ).toBeVisible();
    } finally {
      resume();
    }
  });
}

test("the palette opens while Overview is still fetching statistics", async ({
  page,
}) => {
  const resume = await holdRequest(page, "**/api/v1/stats");
  try {
    await page.goto("/");
    await page.keyboard.press("ControlOrMeta+k");
    await expect(page.getByRole("dialog", { name: /palette/i })).toBeVisible();
  } finally {
    resume();
  }
});

test("confirmed archive initialization pauses page queries until the archive opens", async ({
  page,
}) => {
  let initializing = true;
  let healthRequests = 0;
  let dataRequests = 0;
  await page.route("**/api/v1/**", async (route) => {
    const path = new URL(route.request().url()).pathname;
    if (path === "/api/v1/health") {
      healthRequests++;
      await route.fulfill({
        json: {
          schema: "ccpeek/v1",
          data: { status: "ok", indexing: initializing, initializing },
        },
      });
    } else {
      if (path !== "/api/v1/events") dataRequests++;
      await route.continue();
    }
  });
  await page.goto("/sessions");
  await expect(page.locator("aside nav")).toBeVisible();
  await expect(
    page.getByText("Opening your archive.", { exact: false }),
  ).toBeVisible();
  // Initial reads can race health. Once initialization is confirmed, even
  // navigating to another page must not start more data requests.
  const before = dataRequests;
  await page
    .getByRole("navigation", { name: "Main" })
    .getByRole("link", { name: "Commands", exact: true })
    .click();
  await expect(page).toHaveURL(/\/commands$/);
  await expect.poll(() => healthRequests).toBeGreaterThanOrEqual(2);
  expect(dataRequests).toBe(before);

  initializing = false;
  await expect(
    page.getByRole("heading", { name: "Commands", exact: true }),
  ).toBeVisible();
  await expect.poll(() => dataRequests).toBeGreaterThan(before);
  await expect(
    page.getByText("Opening your archive.", { exact: false }),
  ).not.toBeVisible();
});

for (const failure of ["network", "http"] as const) {
  test(`first health ${failure} failure recovers without focus or reload`, async ({
    page,
  }) => {
    let available = false;
    let attempts = 0;
    let navigations = 0;
    page.on("request", (request) => {
      if (request.isNavigationRequest() && request.frame() === page.mainFrame())
        navigations++;
    });
    // Recovery must come from health polling, not a delayed SSE invalidate.
    await page.route("**/api/v1/events", (route) =>
      route.fulfill({ status: 501, body: "disabled for this test" }),
    );
    await page.route("**/api/v1/health", async (route) => {
      attempts++;
      if (available) return route.continue();
      if (failure === "network") return route.abort();
      return route.fulfill({
        status: 503,
        json: { error: "synthetic unavailable" },
      });
    });
    await page.goto("/sessions");
    await expect(page.getByRole("alert")).toContainText(
      "Retrying automatically",
    );
    await expect(page.getByRole("button", { name: "Retry now" })).toBeVisible();
    const beforeRecovery = attempts;
    available = true;
    await expect(
      page.getByRole("heading", { name: "Projects", exact: true }),
    ).toBeVisible();
    await expect(page.getByRole("alert")).not.toBeVisible();
    expect(attempts).toBeGreaterThan(beforeRecovery);
    expect(navigations).toBe(1);
  });
}

test("unfinished archive runs warn and recover without local indexing or SSE", async ({
  page,
}) => {
  let status = "running";
  let healthRequests = 0;
  let navigations = 0;
  page.on("request", (request) => {
    if (request.isNavigationRequest() && request.frame() === page.mainFrame())
      navigations++;
  });
  await page.route("**/api/v1/events", (route) =>
    route.fulfill({ status: 501, body: "disabled for this test" }),
  );
  await page.route("**/api/v1/health", (route) => {
    healthRequests++;
    return route.fulfill({
      json: {
        schema: "ccpeek/v1",
        data: {
          status: "ok",
          indexing: false,
          archive: { lastRun: { status } },
        },
      },
    });
  });
  await page.goto("/sessions");
  const warning = page
    .getByRole("status")
    .filter({ hasText: "An index pass is running or was interrupted." });
  await expect(warning).toBeVisible();
  await expect(warning).toContainText("ccpeek ingest");
  await expect(
    page.getByRole("heading", { name: "Projects", exact: true }),
  ).toBeVisible();
  await expect.poll(() => healthRequests).toBeGreaterThanOrEqual(2);
  status = "ok";
  await expect(warning).not.toBeVisible();
  await expect(
    page.getByRole("heading", { name: "Projects", exact: true }),
  ).toBeVisible();
  expect(navigations).toBe(1);
});

test("failed initialization keeps the shell and reports the failure", async ({
  page,
}) => {
  await page.route("**/api/v1/health", (route) =>
    route.fulfill({
      json: {
        schema: "ccpeek/v1",
        data: {
          status: "ok",
          indexing: true,
          initializing: true,
          bootstrap: {
            state: "failed",
            error: "Archive initialization failed.",
          },
        },
      },
    }),
  );
  await page.goto("/");
  await expect(page.locator("aside nav")).toBeVisible();
  await expect(
    page.getByText(
      "Archive initialization failed. Check the terminal and restart ccpeek to retry.",
      { exact: true },
    ),
  ).toBeVisible();
  await expect(
    page.getByText("Opening your archive.", { exact: false }),
  ).not.toBeVisible();
});
