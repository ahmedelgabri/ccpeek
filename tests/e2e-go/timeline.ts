import { expect, type Page } from "@playwright/test";

// The fixture separates the older unpriced activity from July 2026 by a year.
export async function selectRecentDays(page: Page) {
  const chart = page.getByRole("img", { name: /drag across the plot/ });
  await expect(chart).toBeVisible();
  const box = await chart.boundingBox();
  if (!box) throw new Error("Timeline has no bounding box");
  const y = box.y + box.height / 2;
  await page.mouse.move(box.x + box.width / 2, y);
  await page.mouse.down();
  await page.mouse.move(box.x + box.width - 16, y, { steps: 5 });
  await page.mouse.up();
  await expect(
    page.getByRole("button", { name: "Reset chart zoom" }),
  ).toBeVisible();
  return box;
}
