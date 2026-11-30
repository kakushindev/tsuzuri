import { expect, test } from "@playwright/test";

test("checks the running API and recovers after a connection loss", async ({ page, context, baseURL }) => {
  const readinessURL = new URL("/readyz", baseURL).href;
  const firstCheck = page.waitForResponse(readinessURL);
  await page.goto("/");
  expect((await firstCheck).status()).toBe(200);
  await expect(page.getByRole("heading", { name: "Tsuzuri Studio" })).toBeVisible();
  const status = page.getByRole("region", { name: "Service connection" }).getByRole("status");
  await expect(status).toContainText("Ready.");

  await context.setOffline(true);
  await page.getByRole("button", { name: "Check connection" }).focus();
  await page.keyboard.press("Enter");
  await expect(status).toContainText("Could not reach the API");
  await expect(page.getByRole("button", { name: "Retry connection" })).toBeFocused();

  await context.setOffline(false);
  const retry = page.waitForResponse(readinessURL);
  await page.keyboard.press("Enter");
  expect((await retry).status()).toBe(200);
  await expect(status).toContainText("Ready.");
});
