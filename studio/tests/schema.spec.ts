/// <reference lib="es2024.promise" />
import { expect, test } from "@playwright/test";

test("previews only enrolled public fields while readiness runs independently", async ({ page, baseURL }) => {
  const schemaURL = new URL("/api/v1/schema", baseURL).href;
  const schema = page.getByRole("region", { name: "Public collections" });
  const connection = page.getByRole("region", { name: "Service connection" });

  // Hold the real schema request, not its response, to observe both panels deterministically.
  const { promise: gate, resolve: release } = Promise.withResolvers<void>();
  await page.route(schemaURL, async route => { await gate; await route.continue(); });
  const loaded = page.waitForResponse(schemaURL);
  try {
    await page.goto("/", { waitUntil: "domcontentloaded" });
    await expect(schema.getByRole("status")).toHaveText("Loading public collections…");
    await expect(connection.getByRole("status")).toContainText("Ready.");
  } finally { release(); }

  const response = await loaded;
  expect(response.status()).toBe(200);
  const { data } = await response.json();
  expect(data.collections.map((collection: { name: string }) => collection.name)).toEqual(["articles"]);
  expect(data.collections[0].fields.map((field: { name: string }) => field.name).sort()).toEqual(["id", "title"]);
  await expect(schema.getByRole("status")).toHaveText("1 public collection available.");
  await expect(schema.getByRole("article")).toHaveCount(1);
  const articles = schema.getByRole("article", { name: "Articles", exact: true });
  await expect(articles.getByRole("heading", { name: "Articles", exact: true })).toBeVisible();
  await expect(articles.getByRole("listitem")).toHaveCount(2);
  const title = articles.getByRole("textbox", { name: "Article title", exact: true });
  await expect(title).toHaveAttribute("type", "text");
  await expect(title).toBeDisabled();
  await expect(articles.getByRole("spinbutton", { name: "ID", exact: true })).toBeDisabled();
  await expect(schema).not.toContainText(/\bbody\b/i);
  await expect(schema.getByRole("button", { name: /save/i })).toHaveCount(0);
});

test("a failed schema refresh clears previews and can be retried by keyboard", async ({ page, context }) => {
  const schema = page.getByRole("region", { name: "Public collections" });
  const connection = page.getByRole("region", { name: "Service connection" });
  let readinessRequests = 0;
  page.on("request", request => { if (new URL(request.url()).pathname === "/readyz") readinessRequests++; });
  await page.goto("/");
  await expect(schema.getByRole("article", { name: "Articles" })).toBeVisible();
  await expect(connection.getByRole("status")).toContainText("Ready.");

  await context.setOffline(true);
  await schema.getByRole("button", { name: "Refresh schema" }).focus();
  await page.keyboard.press("Enter");
  await expect(schema.getByRole("status")).toContainText("Could not load the public schema");
  await expect(schema.getByRole("article")).toHaveCount(0);
  await expect(connection.getByRole("status")).toContainText("Ready.");
  await expect(schema.getByRole("button", { name: "Retry schema" })).toBeFocused();

  await context.setOffline(false);
  await page.keyboard.press("Enter");
  await expect(schema.getByRole("article", { name: "Articles" })).toBeVisible();
  expect(readinessRequests).toBe(1);
});
