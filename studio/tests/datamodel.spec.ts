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

const drawer = (page: Page) => page.getByRole("dialog");

async function createField(page: Page, kind: string, key: string, setup?: (d: ReturnType<typeof drawer>) => Promise<void>) {
  await page.getByRole("button", { name: "Create field" }).click();
  await drawer(page).getByRole("button", { name: kind, exact: true }).click();
  const d = drawer(page);
  // Firefox and WebKit can swallow a fill made while one drawer replaces the
  // other; the key must hold before anything else happens.
  await expect(async () => {
    await d.getByLabel("Key").fill(key);
    await expect(d.getByLabel("Key")).toHaveValue(key, { timeout: 500 });
  }).toPass({ timeout: 5000 });
  if (setup) await setup(d);
  await d.getByRole("button", { name: "Save" }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page.getByRole("list", { name: "Fields" }).getByText(key, { exact: true })).toBeVisible();
}

test.describe.configure({ mode: "serial" });

test("an admin builds a schema in the browser only", async ({ page }) => {
  await signIn(page, "/admin/settings/data-model");
  await expect(page.getByRole("heading", { level: 1, name: "Schema" })).toBeVisible();
  await expect(page.getByRole("list", { name: "Collections" })).toContainText("Clubs");
  await axe(page);

  // A folder, then a collection inside it with system fields.
  await page.getByRole("button", { name: "Create folder" }).click();
  await drawer(page).getByLabel("Name").fill("market");
  await drawer(page).getByRole("button", { name: "Create folder" }).click();
  await expect(page.getByRole("list", { name: "Collections" })).toContainText("Market");

  await page.getByRole("button", { name: "Create collection" }).click();
  const d = drawer(page);
  await d.getByLabel("Name").fill("Bad Name");
  await expect(d.getByText("Use lowercase letters")).toBeVisible();
  await axe(page); // drawer open with a field error
  await d.getByLabel("Name").fill("brands");
  await choose(d.getByLabel("Folder"), "market");
  await d.getByRole("button", { name: "Create collection" }).click();
  await expect(page).toHaveURL(/\/admin\/settings\/data-model\/brands$/);
  await createField(page, "Input", "name", async f => {
    await f.getByRole("tab", { name: "Field" }).click();
    await f.getByLabel("Required").check();
  });

  await page.goto("/admin/settings/data-model");
  await page.getByRole("button", { name: "Create collection" }).click();
  await drawer(page).getByLabel("Name").fill("market_items");
  await choose(drawer(page).getByLabel("Primary key"), "uuid");
  await choose(drawer(page).getByLabel("Folder"), "market");
  for (const f of ["Status", "Created by", "Created on"]) await drawer(page).getByLabel(f).check();
  await drawer(page).getByRole("button", { name: "Create collection" }).click();
  await expect(page).toHaveURL(/market_items$/);
  await expect(page.getByRole("list", { name: "Fields" })).toContainText("user_created");

  // Fields of several kinds.
  await createField(page, "Input", "title");
  await createField(page, "Textarea", "summary");
  await createField(page, "Toggle", "featured");
  await createField(page, "Datetime", "launch");
  await createField(page, "Dropdown", "size", async f => {
    await f.getByRole("tab", { name: "Interface" }).click();
    await f.getByRole("button", { name: "Add choice" }).click();
    await f.getByLabel("Text for choice 1").fill("Small");
    await f.getByLabel("Value for choice 1").fill("s");
  });
  await createField(page, "Divider", "details_divider");
  // Decimal with precision.
  await createField(page, "Input", "price", async f => {
    await choose(f.getByLabel("Type"), "decimal");
    await f.getByLabel("Precision").fill("12");
    await f.getByLabel("Scale").fill("2");
  });
  // Relations: many to one, many to many, translations, image.
  await createField(page, "Many to one", "brand", async f => {
    await f.getByRole("tab", { name: "Relationship" }).click();
    await choose(f.getByLabel("Related collection"), "brands");
  });
  await createField(page, "Many to many", "related", async f => {
    await f.getByRole("tab", { name: "Relationship" }).click();
    await choose(f.getByLabel("Related collection"), "brands");
  });
  await createField(page, "Translations", "translations");
  await createField(page, "Image", "cover");
  await axe(page);
  if (shots) await page.screenshot({ path: `${shots}/datamodel-collection.png`, fullPage: true });

  // Edit a field: the drawer's tabs, validation saved.
  await page.getByRole("list", { name: "Fields" }).getByRole("button", { name: "Title", exact: true }).click();
  await drawer(page).getByRole("tab", { name: "Validation" }).click();
  await drawer(page).getByLabel("Validation rule").fill('{"title": {"_nempty": true}}');
  await drawer(page).getByLabel("Validation message").fill("Give it a title");
  await axe(page);
  if (shots) await page.screenshot({ path: `${shots}/field-drawer.png` });
  await drawer(page).getByRole("button", { name: "Save" }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);

  // Reorder fields with the keyboard alternative.
  await page.getByRole("button", { name: "Reorder Summary" }).press("ArrowUp");
  await expect(page.getByRole("button", { name: "Reorder Summary" })).toBeFocused();

  // The schema works through the API right away.
  const api = page.request;
  const brand = await api.post("/api/v1/items/brands", { data: { name: "Acme" }, headers: { Origin: new URL(page.url()).origin } });
  expect(brand.status()).toBe(200);
  const brandId = (await brand.json()).data.id;
  const item = await api.post("/api/v1/items/market_items?fields=title,price,brand.name,status", {
    data: { title: "Hoodie", price: "199000.50", brand: brandId }, headers: { Origin: new URL(page.url()).origin } });
  expect(await item.json()).toMatchObject({ data: { title: "Hoodie", price: "199000.50", brand: { name: "Acme" }, status: "draft" } });
  const invalid = await api.post("/api/v1/items/market_items", { data: { title: "" }, headers: { Origin: new URL(page.url()).origin } });
  expect((await invalid.json()).error.message).toBe("Give it a title");

  // The new collections show in the content navigation, inside the folder.
  await page.goto("/admin/content");
  const nav = page.getByRole("navigation", { name: "Collections" });
  await expect(nav.getByRole("button", { name: "Market" })).toBeVisible();
  await expect(nav.getByRole("link", { name: "Market items", exact: true })).toBeVisible();
  await expect(nav.getByRole("link", { name: "Market items translations" })).toHaveCount(0); // hidden junction
});

test("collection settings, translations and deletion", async ({ page }) => {
  await signIn(page, "/admin/settings/data-model/brands");
  await page.getByLabel("Name translations").fill('[{"language": "id-ID", "translation": "Merek"}]');
  await page.getByLabel("Display template").fill("{{name}}");
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page.getByText("Saved.")).toBeVisible();

  // A custom $t: string.
  await page.goto("/admin/settings/translations");
  await page.getByRole("button", { name: "Add translation" }).click();
  await drawer(page).getByLabel("Key").fill("brand_note");
  await drawer(page).getByLabel("Value").fill("Merek produk");
  await drawer(page).getByRole("button", { name: "Save" }).click();
  await expect(page.getByRole("table", { name: "Translations" })).toContainText("Merek produk");
  await axe(page);

  // Deleting needs the typed name.
  await page.goto("/admin/settings/data-model/market_items");
  await page.getByRole("button", { name: "Delete collection" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Delete collection" }).click();
  await expect(page.getByLabel("Type market_items to confirm")).toHaveAttribute("aria-invalid", "true");
  await page.getByLabel("Type market_items to confirm").fill("market_items");
  await page.getByRole("dialog").getByRole("button", { name: "Delete collection" }).click();
  await expect(page).toHaveURL(/\/admin\/settings\/data-model$/);
  // Junctions stay (as in the reference CMS); the collection itself is gone.
  await expect(page.getByRole("list", { name: "Collections" }).getByRole("link", { name: "Market items", exact: true })).toHaveCount(0);
});

test("users, roles and the permission matrix", async ({ page }) => {
  await signIn(page, "/admin/settings/policies");
  await page.getByRole("button", { name: "Create policy" }).click();
  await drawer(page).getByLabel("Name").fill("Market editors");
  await drawer(page).getByRole("button", { name: "Save" }).click();
  await expect(page).toHaveURL(/\/admin\/settings\/policies\/[0-9a-f-]+$/);
  await page.getByRole("button", { name: "Read on brands: no access" }).click();
  await page.getByRole("menuitem", { name: "All access" }).click();
  await expect(page.getByRole("button", { name: "Read on brands: full access" })).toBeVisible();
  await page.getByRole("button", { name: "Update on brands: no access" }).click();
  await page.getByRole("menuitem", { name: "Use custom" }).click();
  await drawer(page).getByLabel("Item rule").fill('{"name": {"_neq": "Locked"}}');
  await drawer(page).getByLabel("Fields").fill("name");
  await drawer(page).getByRole("button", { name: "Save" }).click();
  await expect(page.getByRole("button", { name: "Update on brands: custom access" })).toBeVisible();
  await axe(page);
  if (shots) await page.screenshot({ path: `${shots}/permissions.png`, fullPage: true });

  // A role with that policy, and a user with that role.
  await page.goto("/admin/settings/policies");
  await page.getByRole("button", { name: "Create role" }).click();
  await drawer(page).getByLabel("Name").fill("Market staff");
  await drawer(page).getByRole("button", { name: "Save" }).click();
  await page.getByRole("group", { name: "Policies for Market staff" }).getByLabel("Market editors").check();

  await page.goto("/admin/users");
  await page.getByRole("button", { name: "Create user" }).click();
  await drawer(page).getByLabel("First name").fill("Sam");
  await drawer(page).getByLabel("Email").fill("sam@example.com");
  await drawer(page).getByLabel("Password").fill("short");
  await choose(drawer(page).getByLabel("Role"), { label: "Market staff" });
  await drawer(page).getByRole("button", { name: "Save" }).click();
  await expect(drawer(page).getByRole("alert")).toContainText("12");
  await drawer(page).getByLabel("Password").fill("sam password 0001");
  await drawer(page).getByRole("button", { name: "Save" }).click();
  await expect(page.getByRole("table", { name: "Users" })).toContainText("sam@example.com");
  await axe(page);

  // Sam signs in and sees exactly what the policy grants.
  await page.context().clearCookies();
  await page.goto("/admin/content");
  await page.getByLabel("Email").fill("sam@example.com");
  await page.getByLabel("Password").fill("sam password 0001");
  await page.getByRole("button", { name: "Sign in" }).click();
  const nav = page.getByRole("navigation", { name: "Collections" });
  await expect(nav.getByRole("link", { name: "Brands" })).toBeVisible();
  await expect(nav.getByRole("link", { name: "Clubs" })).toHaveCount(0);
});
