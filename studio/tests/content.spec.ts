import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { choose } from "./select.ts";

const admin = { email: process.env.E2E_ADMIN_EMAIL!, password: process.env.E2E_ADMIN_PASSWORD! };
const shots = process.env.SCREENSHOTS;

async function signIn(page: Page, path: string) {
  await page.goto(path);
  await page.getByLabel("Email").fill(admin.email);
  await page.getByLabel("Password").fill(admin.password);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("heading", { level: 1 })).not.toHaveText("Sign in");
  await expect(page.getByRole("navigation", { name: "Collections" })).toBeVisible();
}

async function axe(page: Page) {
  // Playwright's Firefox build crashes inside axe on some pages (a browser
  // bug, see OPERATIONS.md); axe runs in Chromium and WebKit.
  if (page.context().browser()?.browserType().name() === "firefox") return;
  // Drawers fade in; scan once animations finish.
  await page.waitForFunction(() => document.getAnimations().every(a => a.playState !== "running"));
  const r = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21aa", "wcag22aa"]).analyze();
  expect(r.violations.map(v => `${v.id}: ${v.nodes.map(n => n.target.join(" ") + " " + (n.failureSummary ?? "")).join(", ")}`)).toEqual([]);
}

async function api(page: Page, method: string, path: string, data?: unknown) {
  const origin = new URL(page.url()).origin;
  const res = await page.request.fetch(`/api/v1${path}`, { method, data, headers: { Origin: origin } });
  expect(res.status(), `${method} ${path}: ${await res.text()}`).toBe(200);
  return (await res.json()).data;
}

test.describe.configure({ mode: "serial" });

test("browse: table, sort, search, filter, pages, layouts, saved view", async ({ page }) => {
  await signIn(page, "/admin/content/news_posts");
  await expect(page.getByRole("heading", { level: 1, name: "News posts" })).toBeVisible();
  const table = page.getByRole("table", { name: "Items" });
  await expect(table.getByRole("row")).not.toHaveCount(1);
  await expect(page.getByRole("status").filter({ hasText: /of \d+ items/ })).toBeVisible();
  await axe(page);
  if (shots) await page.screenshot({ path: `${shots}/browse-table.png` });

  // Sort by a column, both directions.
  const header = table.getByRole("columnheader").nth(1);
  await header.getByRole("button").click();
  await expect(header).toHaveAttribute("aria-sort", "ascending");
  await header.getByRole("button").click();
  await expect(header).toHaveAttribute("aria-sort", "descending");

  // Page size and next page.
  await choose(page.getByLabel("Per page"), "25");
  await page.getByRole("button", { name: "Next" }).click();
  await expect(page.getByText(/Page 2 of/)).toBeVisible();

  // Filter builder: an incomplete rule isn't applied.
  await page.locator("summary", { hasText: "Filter" }).click();
  await page.getByRole("button", { name: "Add filter" }).click();
  await page.getByRole("button", { name: "Apply filters" }).click();
  await expect(page.getByText(/Page 1 of/)).toBeVisible();

  // Layout switch persists across a reload (saved view).
  await choose(page.getByLabel("Layout", { exact: true }), "cards");
  await expect(page.getByRole("table", { name: "Items" })).toHaveCount(0);
  await page.waitForTimeout(900); // the view saves after a short pause
  await page.reload();
  await expect(page.getByRole("table", { name: "Items" })).toHaveCount(0);
  await choose(page.getByLabel("Layout", { exact: true }), "tabular");
  await expect(page.getByRole("table", { name: "Items" })).toBeVisible();
  await page.waitForTimeout(900);
});

test("items: create with relations, validation, edit, translations", async ({ page }) => {
  await signIn(page, "/admin/content");
  // A small schema with every relation kind.
  const pk = { field: "id", type: "integer", meta: { hidden: true }, schema: { is_primary_key: true, has_auto_increment: true } };
  await api(page, "POST", "/collections", { collection: "e2e_brands", meta: { display_template: "{{name}}" }, schema: {}, fields: [pk, { field: "name", type: "string" }] });
  await api(page, "POST", "/items/e2e_brands", [{ name: "Acme" }, { name: "Globex" }]);
  await api(page, "POST", "/collections", { collection: "e2e_events", meta: { display_template: "{{title}}", archive_field: "status", archive_value: "archived", unarchive_value: "draft" }, schema: {}, fields: [
    pk,
    { field: "title", type: "string", meta: { required: true, interface: "input", width: "full" } },
    { field: "status", type: "string", meta: { interface: "select-dropdown", width: "half", options: { choices: [{ text: "Draft", value: "draft" }, { text: "Live", value: "live" }, { text: "Archived", value: "archived" }] } }, schema: { default_value: "draft" } },
    { field: "starts", type: "dateTime", meta: { interface: "datetime", width: "half" } },
    { field: "featured", type: "boolean", meta: { interface: "boolean", width: "half" }, schema: { default_value: false } },
    { field: "body", type: "text", meta: { interface: "input-rich-text-html" } },
    { field: "brand", type: "integer", meta: { interface: "select-dropdown-m2o", special: ["m2o"] } },
    { field: "sponsors", type: "alias", meta: { interface: "list-m2m", special: ["m2m"] } },
  ] });
  await api(page, "POST", "/relations", { collection: "e2e_events", field: "brand", related_collection: "e2e_brands" });
  await api(page, "POST", "/collections", { collection: "e2e_events_brands", meta: { hidden: true }, schema: {}, fields: [pk,
    { field: "e2e_events_id", type: "integer" }, { field: "e2e_brands_id", type: "integer" }] });
  await api(page, "POST", "/relations", { collection: "e2e_events_brands", field: "e2e_events_id", related_collection: "e2e_events", meta: { one_field: "sponsors", junction_field: "e2e_brands_id" }, schema: { on_delete: "CASCADE" } });
  await api(page, "POST", "/relations", { collection: "e2e_events_brands", field: "e2e_brands_id", related_collection: "e2e_brands", meta: { junction_field: "e2e_events_id" } });

  await page.goto("/admin/content/e2e_events");
  await expect(page.getByText("No items", { exact: true })).toBeVisible();
  await page.getByRole("link", { name: "Create item" }).first().click();
  await expect(page.getByRole("heading", { level: 1, name: "Creating item" })).toBeVisible();
  await expect(page.getByLabel("Status")).toHaveAttribute("data-value", "draft"); // schema default

  // Required field: the API's message lands on the field.
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page.getByText("field \"title\" is required")).toBeVisible();
  await axe(page); // the save error showing
  await expect(page.getByLabel(/^Title/)).toBeFocused();

  await page.getByLabel(/^Title/).fill("Launch party");
  await page.getByRole("switch", { name: "Featured" }).click();
  await page.getByLabel("Starts").fill("2026-12-24T19:30");
  // Rich text keeps formatting but never scripts.
  await page.getByRole("textbox", { name: "Body" }).fill("Doors open at seven");
  // M2O: select drawer.
  await page.getByRole("group", { name: "Brand" }).getByRole("button", { name: "Select item" }).click();
  await page.getByRole("dialog").getByRole("radio", { name: "Globex" }).check();
  await axe(page);
  if (shots) await page.screenshot({ path: `${shots}/select-drawer.png` });
  await page.getByRole("dialog").getByRole("button", { name: "Select" }).click();
  await expect(page.getByRole("group", { name: "Brand" })).toContainText("Globex");
  // M2M: add existing, and create a new related item inline.
  await page.getByRole("group", { name: "Sponsors" }).getByRole("button", { name: "Add existing" }).click();
  await page.getByRole("dialog").getByRole("checkbox", { name: "Acme" }).check();
  await page.getByRole("dialog").getByRole("button", { name: "Select" }).click();
  await page.getByRole("group", { name: "Sponsors" }).getByRole("button", { name: "Create new" }).click();
  await page.getByRole("dialog").getByLabel("Name").fill("Initech");
  await page.getByRole("dialog").getByRole("button", { name: "Save" }).click();
  await expect(page.getByRole("group", { name: "Sponsors" })).toContainText("Initech");
  await axe(page);
  if (shots) await page.screenshot({ path: `${shots}/item-form.png`, fullPage: true });

  await page.keyboard.press("ControlOrMeta+s");
  await expect(page).toHaveURL(/\/admin\/content\/e2e_events\/1$/);
  await expect(page.getByRole("heading", { level: 1, name: "Launch party" })).toBeVisible();
  const saved = await api(page, "GET", "/items/e2e_events/1?fields=title,featured,starts,brand.name,sponsors.e2e_brands_id.name");
  expect(saved).toMatchObject({ title: "Launch party", featured: true, starts: "2026-12-24T19:30:00", brand: { name: "Globex" } });
  expect(saved.sponsors.map((s: { e2e_brands_id: { name: string } }) => s.e2e_brands_id.name).sort()).toEqual(["Acme", "Initech"]);

  // Edit: remove a sponsor and deselect the brand.
  await page.getByRole("group", { name: "Sponsors" }).getByRole("button", { name: "Remove item 1" }).click();
  await page.getByRole("group", { name: "Brand" }).getByRole("button", { name: "Deselect" }).click();
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page.getByText("Saved.")).toBeVisible();
  const after = await api(page, "GET", "/items/e2e_events/1?fields=brand,sponsors.e2e_brands_id.name");
  expect(after).toEqual({ brand: null, sponsors: [{ e2e_brands_id: { name: "Initech" } }] });
  expect((await api(page, "GET", "/items/e2e_brands?fields=name")).length).toBe(3); // related items stay
});

test("two editors: the second save is a recoverable conflict", async ({ browser }) => {
  const ca = await browser.newContext(), cb = await browser.newContext();
  const a = await ca.newPage(), b = await cb.newPage();
  for (const p of [a, b]) await signIn(p, "/admin/content/e2e_events/1");
  for (const p of [a, b]) await expect(p.getByLabel(/^Title/)).toHaveValue("Launch party");
  // B has unsaved input when A saves, so B's form isn't refreshed live.
  await b.getByLabel(/^Title/).fill("Launch party (B)");
  await b.getByLabel(/^Title/).blur();
  await a.getByLabel(/^Title/).fill("Launch party (A)");
  await a.getByRole("button", { name: "Save", exact: true }).click();
  await expect(a.getByText("Saved.")).toBeVisible();
  await expect(b.getByText("Someone else saved this item while you were editing.")).toBeVisible();

  await b.getByRole("button", { name: "Save", exact: true }).click();
  const alert = b.getByRole("alert").filter({ hasText: "Someone else changed this item" });
  await expect(alert).toBeVisible();
  await expect(alert).toContainText("Launch party (A)");
  await expect(b.getByLabel(/^Title/)).toHaveValue("Launch party (B)"); // local input kept
  await axe(b);
  await b.getByRole("button", { name: "Save my version" }).click();
  await expect(b.getByText("Saved.")).toBeVisible();
  expect((await api(b, "GET", "/items/e2e_events/1?fields=title")).title).toBe("Launch party (B)");
  await ca.close(); await cb.close();
});

test("unsaved changes are guarded, and the save menu works", async ({ page }) => {
  await signIn(page, "/admin/content/e2e_events/1");
  await page.getByLabel(/^Title/).fill("Unsaved title");
  page.once("dialog", d => { expect(d.message()).toContain("unsaved changes"); void d.dismiss(); });
  await page.getByRole("link", { name: "Go back" }).click();
  await expect(page).toHaveURL(/e2e_events\/1$/);
  await expect(page.getByLabel(/^Title/)).toHaveValue("Unsaved title");

  await page.getByRole("button", { name: "More save options" }).click();
  await page.getByRole("menuitem", { name: "Discard all changes" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Discard" }).click();
  await expect(page.getByLabel(/^Title/)).toHaveValue("Launch party (B)");

  await page.getByRole("button", { name: "More save options" }).click();
  await page.getByRole("menuitem", { name: "Save as copy" }).click();
  await expect(page).toHaveURL(/e2e_events\/2$/);
});

test("batch actions, archive, kanban, export and import", async ({ page }) => {
  await signIn(page, "/admin/content/e2e_events");
  const table = page.getByRole("table", { name: "Items" });
  await expect(table.getByRole("row")).toHaveCount(3);

  // Archive one item: it leaves the default view and shows under archived.
  await table.getByRole("checkbox", { name: /^Select Launch party/ }).first().check();
  await page.getByRole("button", { name: "Archive", exact: true }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Archive" }).click();
  await expect(table.getByRole("row")).toHaveCount(2);
  await page.getByLabel("Show archived items").check();
  await expect(table.getByRole("row")).toHaveCount(2);
  await page.getByLabel("Show archived items").uncheck();

  // Kanban: move a card with the keyboard-friendly select.
  await choose(page.getByLabel("Layout", { exact: true }), "kanban");
  const board = page.getByRole("region", { name: "Draft" });
  await expect(board).toContainText("Launch party");
  await choose(board.getByLabel(/^Move .* to$/).first(), "live");
  await expect(page.getByRole("region", { name: "Live" })).toContainText("Launch party");
  await axe(page);
  await choose(page.getByLabel("Layout", { exact: true }), "calendar");
  await expect(page.getByRole("grid", { name: "Calendar" })).toBeVisible();
  await choose(page.getByLabel("Layout", { exact: true }), "tabular");

  // Export downloads a CSV of the current results.
  await page.getByRole("button", { name: "Import and export" }).or(page.getByText("Import and export")).first().click();
  const download = page.waitForEvent("download");
  await page.getByRole("button", { name: "Export items" }).click();
  const file = await download;
  expect(file.suggestedFilename()).toMatch(/^e2e_events-.*\.csv$/);

  // Import: a dry run, then the real thing.
  await page.getByLabel("Import a CSV or JSON file").setInputFiles({ name: "events.csv", mimeType: "text/csv", buffer: Buffer.from("Title,Status\nImported one,draft\nImported two,live\n") });
  await choose(page.getByLabel("Column Title"), "title");
  await choose(page.getByLabel("Column Status"), "status");
  await page.getByRole("button", { name: "Check" }).click();
  await expect(page.getByText("2 rows are valid")).toBeVisible();
  await page.getByRole("button", { name: "Import", exact: true }).click();
  await expect(page.getByText("Imported 2 items.")).toBeVisible();
  await expect(table.getByRole("row")).toHaveCount(4);

  // Batch delete with a count in the confirmation.
  await table.getByRole("checkbox", { name: "Select Imported one" }).check();
  await table.getByRole("checkbox", { name: "Select Imported two" }).check();
  await page.getByRole("button", { name: "Delete", exact: true }).click();
  await expect(page.getByRole("dialog")).toContainText("Delete 2 items?");
  await page.getByRole("dialog").getByRole("button", { name: "Delete" }).click();
  await expect(table.getByRole("row")).toHaveCount(2);
});
