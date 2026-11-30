/// <reference lib="es2024.promise" />
import { expect, test, type Locator, type Page } from "@playwright/test";

const editorEmail = process.env.E2E_EDITOR_EMAIL ?? "";
const editorPassword = process.env.E2E_EDITOR_PASSWORD ?? "";

test.beforeAll(() => {
  if (!editorEmail || !editorPassword) throw new Error("Set E2E_EDITOR_EMAIL and E2E_EDITOR_PASSWORD to an editor account.");
});

function browser(page: Page) {
  const region = page.getByRole("region", { name: "Browse content" });
  const results = region.getByRole("region", { name: "Articles", exact: true });
  const table = results.getByRole("table", { name: "Articles", exact: true });
  return {
    region,
    results,
    table,
    search: region.getByRole("searchbox", { name: "Search Articles" }),
    status: results.getByRole("status"),
    titles: table.locator("tbody").getByRole("button"),
    ids: table.locator("tbody tr td:first-child"),
    header: (name: string) => table.getByRole("columnheader", { name, exact: true }),
    sort: (name: string) => table.getByRole("columnheader", { name, exact: true }).getByRole("button"),
    preview: region.getByRole("complementary", { name: "Preview" }),
    views: region.getByRole("region", { name: "Saved views" }),
  };
}

const settled = /^(Showing \d+ of \d+ items|\d+ items?)\.$/;

/** Loads every page and returns the row ids in display order. */
async function loadAll(page: Page): Promise<string[]> {
  const { results, status, ids } = browser(page);
  const more = results.getByRole("button", { name: /load more/i });
  await expect(status).toHaveText(settled);
  while (await more.count() > 0) {
    const before = await ids.count();
    await more.click();
    await expect.poll(() => ids.count()).toBeGreaterThan(before);
    await expect(status).toHaveText(settled);
  }
  await expect(status).toHaveText(/^\d+ items?\.$/);
  return ids.allTextContents();
}

function total(text: string | null): number {
  const match = /(\d+) items?\.$/.exec(text ?? "");
  if (!match) throw new Error(`No total in status: ${text}`);
  return Number(match[1]);
}

async function signIn(page: Page) {
  const account = page.getByRole("region", { name: "Account" });
  await account.getByRole("textbox", { name: "Email" }).fill(editorEmail);
  await account.getByLabel("Password").fill(editorPassword);
  await account.getByLabel("Password").press("Enter");
  await expect(account.getByRole("button", { name: "Sign out" })).toBeVisible();
}

/** Waits until rows are shown and every title satisfies `check`, i.e. the debounced query has landed. */
async function expectTitles(titles: Locator, check: (title: string) => boolean) {
  await expect.poll(async () => {
    const all = await titles.allTextContents();
    return all.length > 0 && all.every(check);
  }).toBe(true);
}

function isList(url: string, predicate: (params: URLSearchParams) => boolean = () => true): boolean {
  const parsed = new URL(url);
  return parsed.pathname === "/api/v1/items/articles" && predicate(parsed.searchParams);
}

async function expectNoEditorData(scope: Locator) {
  await expect(scope.getByRole("columnheader", { name: "Body" })).toHaveCount(0);
  await expect(scope.getByRole("columnheader", { name: "Restricted" })).toHaveCount(0);
  await expect(scope).not.toContainText("Bulk body");
  await expect(scope).not.toContainText("Approved text.");
}

test("anonymous readers page through only unrestricted articles without skips or duplicates", async ({ page, request }) => {
  const { region, table, status, search, header } = browser(page);
  await page.goto("/");
  await expect(region.getByRole("navigation", { name: "Collections" }).getByRole("button", { name: "Articles" }))
    .toHaveAttribute("aria-current", "true");
  await expect(status).toHaveText(/^Showing 25 of \d+ items\.$/);
  await expect(table.getByRole("columnheader")).toHaveCount(2);
  await expect(header("ID")).toBeVisible();
  await expect(header("Article title")).toBeVisible();
  await expectNoEditorData(region);

  // The settled total is the API's own authorization-filtered count.
  const api = await request.get("/api/v1/items/articles?count=true&limit=1");
  expect(api.status()).toBe(200);
  const expected = (await api.json()).meta.pagination.total as number;
  expect(total(await status.textContent())).toBe(expected);

  const ids = await loadAll(page);
  expect(ids).toHaveLength(expected);
  expect(new Set(ids).size).toBe(ids.length);
  await expect(table).not.toContainText("Embargoed findings");

  await search.fill("Embargoed");
  await expect(status).toHaveText("No items match the current search.");
  await expect(status).toHaveAttribute("data-state", "empty");
  await expect(table).toHaveCount(0);
});

test("search keeps focus, narrows rows and drops superseded requests", async ({ page }) => {
  const { results, status, search, titles } = browser(page);
  await page.goto("/");
  await expect(status).toHaveText(/^Showing 25 of \d+ items\.$/);
  const unfiltered = total(await status.textContent());

  // Hold searched pages so the retained rows and the superseded request can be observed.
  const { promise: gate, resolve: release } = Promise.withResolvers<void>();
  await page.route(url => isList(url.href, params => params.has("search")), async route => {
    await gate;
    await route.continue().catch(() => { /* The studio already aborted this request. */ });
  });
  try {
    const stale = page.waitForRequest(r => isList(r.url(), params => params.get("search") === "Res"));
    await search.click();
    await search.pressSequentially("Res");
    const superseded = await stale;
    await expect(status).toHaveText("Updating Articles…");
    await expect(results).toHaveAttribute("aria-busy", "true");
    await expect(titles).toHaveCount(25); // Same collection: the previous rows stay on screen.
    await expect(search).toBeFocused();

    const fresh = page.waitForRequest(r => isList(r.url(), params => params.get("search") === "Research digest"));
    await search.pressSequentially("earch digest", { delay: 20 });
    await fresh;
    await expect.poll(() => superseded.failure()).not.toBeNull();
    await expect(search).toBeFocused();
  } finally { release(); }

  await expect(status).toHaveText(settled);
  await expect(results).toHaveAttribute("aria-busy", "false");
  await expect(search).toBeFocused();
  await expect(search).toHaveValue("Research digest");
  const narrowed = total(await status.textContent());
  expect(narrowed).toBeGreaterThan(0);
  expect(narrowed).toBeLessThan(unfiltered);
  await expectTitles(titles, title => title === "Research digest");
});

test("sort header buttons toggle aria-sort and keep pagination stable on duplicate titles", async ({ page }) => {
  const { status, header, sort, titles } = browser(page);
  await page.goto("/");
  await expect(status).toHaveText(/^Showing 25 of \d+ items\.$/);
  await expect(header("ID")).toHaveAttribute("aria-sort", "ascending");
  await expect(header("Article title")).not.toHaveAttribute("aria-sort");

  await sort("Article title").click();
  await expect(header("Article title")).toHaveAttribute("aria-sort", "ascending");
  await expect(header("ID")).not.toHaveAttribute("aria-sort");
  await expect(sort("Article title")).toBeFocused();
  await expect(status).toHaveText(settled);
  await expect(titles.first()).toHaveText("Field notes");

  await page.keyboard.press("Enter");
  await expect(header("Article title")).toHaveAttribute("aria-sort", "descending");
  await expect(sort("Article title")).toBeFocused();
  await expect(status).toHaveText(settled);
  await expect(titles.first()).toHaveText("Winter notes");

  const all = await loadAll(page);
  expect(new Set(all).size).toBe(all.length);
  expect(all).toHaveLength(total(await status.textContent()));
  const names = await titles.allTextContents();
  expect(names).toEqual([...names].sort().reverse());
});

test("a slow preview shows its own loading state while the table stays interactive", async ({ page }) => {
  const { status, search, header, sort, titles, preview } = browser(page);
  await page.goto("/");
  await expect(status).toHaveText(/^Showing 25 of \d+ items\.$/);

  const { promise: gate, resolve: release } = Promise.withResolvers<void>();
  await page.route(url => url.pathname.startsWith("/api/v1/items/articles/"), async route => {
    await gate;
    await route.continue().catch(() => { /* Aborted by the studio. */ });
  });
  const name = (await titles.first().textContent()) ?? "";
  try {
    await titles.first().click();
    await expect(preview).toBeVisible();
    await expect(preview).toHaveAttribute("aria-busy", "true");
    await expect(preview.getByRole("status")).toHaveText(`Loading “${name}”…`);

    // The held detail request blocks neither sorting nor searching.
    await sort("Article title").click();
    await expect(header("Article title")).toHaveAttribute("aria-sort", "ascending");
    await expect(status).toHaveText(settled);
    await search.click();
    await search.pressSequentially("notes");
    await expect(search).toBeFocused();
    await expect(status).toHaveText(settled);
    await expectTitles(titles, title => title.toLowerCase().includes("notes"));
    await expect(preview.getByRole("status")).toHaveText(`Loading “${name}”…`);
  } finally { release(); }

  await expect(preview.getByRole("status")).toHaveText(`Showing “${name}”.`);
  await expect(preview).toHaveAttribute("aria-busy", "false");
  await expect(preview.getByRole("definition").nth(1)).toHaveText(name);
  await preview.getByRole("button", { name: "Close preview" }).click();
  await expect(preview).toHaveCount(0);
});

test("signing out clears the editor's rows, preview and views immediately", async ({ page }) => {
  const { region, results, table, status, header, titles, preview, views } = browser(page);
  await page.goto("/");
  await expect(status).toHaveText(settled);
  await signIn(page);
  await expect(header("Body")).toBeVisible();
  await expect(status).toHaveText(settled);
  await expect(table).toContainText("Bulk body");
  await expect(views).toBeVisible();
  await titles.first().click();
  await expect(preview.getByRole("status")).toHaveText(/^Showing “/);
  await expect(preview.getByRole("term").filter({ hasText: "Body" })).toBeVisible();

  // Hold the anonymous list so the moment between sign-out and the new rows is observable.
  const { promise: gate, resolve: release } = Promise.withResolvers<void>();
  await page.route(url => isList(url.href), async route => {
    await gate;
    await route.continue().catch(() => { /* Superseded. */ });
  });
  try {
    await page.getByRole("region", { name: "Account" }).getByRole("button", { name: "Sign out" }).click();
    await expect(page.getByRole("region", { name: "Account" }).getByRole("textbox", { name: "Email" })).toBeVisible();
    await expect(status).toHaveText("Loading Articles…");
    await expect(results).toHaveAttribute("aria-busy", "true");
    await expect(table).toHaveCount(0);
    await expect(preview).toHaveCount(0);
    await expect(views).toHaveCount(0);
    await expectNoEditorData(region);
  } finally { release(); }

  await expect(status).toHaveText(/^Showing 25 of \d+ items\.$/);
  await expect(table.getByRole("columnheader")).toHaveCount(2);
  await expectNoEditorData(region);
  await expect(preview).toHaveCount(0);
  await expect(views).toHaveCount(0);
});

test("an editor saves a view and reapplies it after a reload", async ({ page }) => {
  const { status, search, header, sort, titles, ids, views } = browser(page);
  const name = `E2E weekly ${Date.now()}`;
  await page.goto("/");
  await signIn(page);
  await expect(views.getByRole("status")).toHaveText(/saved views?|No saved views/);

  await search.fill("Weekly");
  await expectTitles(titles, title => title === "Weekly update");
  await sort("ID").click();
  await expect(header("ID")).toHaveAttribute("aria-sort", "descending");
  await expect(status).toHaveText(settled);

  try {
    await views.getByRole("textbox", { name: "View name" }).fill(name);
    await views.getByRole("button", { name: "Save view" }).click();
    await expect(views.getByRole("status")).toHaveText(`Saved view “${name}”.`);
    await expect(views.getByRole("textbox", { name: "View name" })).toHaveValue("");
    await expect(views.getByRole("listitem").filter({ hasText: name })).toBeVisible();

    // Back to the default query, then reapply from a fresh page load.
    await page.reload();
    await expect(status).toHaveText(/^Showing 25 of \d+ items\.$/);
    await expect(search).toHaveValue("");
    await expect(header("ID")).toHaveAttribute("aria-sort", "ascending");
    await views.getByRole("button", { name: `Apply ${name}` }).click();
    await expect(views.getByRole("status")).toHaveText(`Applied view “${name}”.`);
    await expect(search).toHaveValue("Weekly");
    await expect(header("ID")).toHaveAttribute("aria-sort", "descending");
    await expect(status).toHaveText(settled);
    await expectTitles(titles, title => title === "Weekly update");
    await expect.poll(async () => {
      const shown = (await ids.allTextContents()).map(Number);
      return shown.length > 1 && shown.every((id, i) => i === 0 || shown[i - 1] > id);
    }).toBe(true);

    await views.getByRole("button", { name: `Delete ${name}` }).click();
    await expect(views.getByRole("status")).toHaveText(`Deleted view “${name}”.`);
    await expect(views.getByRole("listitem").filter({ hasText: name })).toHaveCount(0);
  } finally {
    // Leave no view behind on failure: the API caps views per collection.
    const session = await page.request.get("/api/v1/session");
    if (session.ok()) {
      const token = (await session.json()).data.csrfToken as string;
      const list = await page.request.get(`/api/v1/views?collection=articles&limit=100`);
      for (const view of list.ok() ? (await list.json()).data as { id: string; name: string }[] : []) {
        if (view.name === name) await page.request.delete(`/api/v1/views/${view.id}`, { headers: { "X-CSRF-Token": token } });
      }
    }
  }
});
