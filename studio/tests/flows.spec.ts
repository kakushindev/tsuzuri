import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { choose } from "./select.ts";

const admin = { email: process.env.E2E_ADMIN_EMAIL!, password: process.env.E2E_ADMIN_PASSWORD! };
const shots = process.env.SCREENSHOTS;

async function signIn(page: Page, path: string) {
  await page.goto(path);
  await page.getByLabel("Email").fill(admin.email);
  await page.getByLabel("Password", { exact: true }).fill(admin.password);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("heading", { level: 1 })).not.toHaveText("Sign in");
}

async function axe(page: Page) {
  // Playwright's Firefox build crashes inside axe on some pages (a browser
  // bug, see OPERATIONS.md); axe runs in Chromium and WebKit.
  if (page.context().browser()?.browserType().name() === "firefox") return;
  await page.waitForFunction(() => document.getAnimations().every(a => a.playState !== "running"));
  const r = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21aa", "wcag22aa"]).analyze();
  expect(r.violations.map(v => `${v.id}: ${v.nodes.map(n => n.target.join(" ")).join(", ")}`)).toEqual([]);
}

async function api(page: Page, method: string, path: string, data?: unknown) {
  const res = await page.request.fetch(`/api/v1${path}`, { method, data, headers: { Origin: new URL(page.url()).origin } });
  expect(res.status(), `${method} ${path}: ${await res.text()}`).toBe(200);
  return (await res.json()).data;
}

test.describe.configure({ mode: "serial" });

test("build a manual flow on the canvas, run it from an item, read its log", async ({ page }) => {
  await signIn(page, "/admin/settings/flows");
  const pk = { field: "id", type: "integer", meta: { hidden: true }, schema: { is_primary_key: true, has_auto_increment: true } };
  await api(page, "POST", "/collections", { collection: "e2e_tasks", meta: { display_template: "{{title}}" }, schema: {}, fields: [pk,
    { field: "title", type: "string", meta: { interface: "input" } }, { field: "status", type: "string", meta: { interface: "input" } }] });
  await api(page, "POST", "/items/e2e_tasks", { title: "Write the report", status: "open" });
  await page.reload();
  await expect(page.getByText("No automations yet")).toBeVisible();
  await axe(page);

  // The flow and its trigger.
  await page.getByRole("button", { name: "Create automation" }).click();
  const drawer = page.getByRole("dialog", { name: "Create automation" });
  await drawer.getByLabel("Name").fill("Mark done");
  await drawer.getByRole("radio", { name: /Manual/ }).check();
  await drawer.getByLabel("e2e_tasks").check();
  await drawer.getByLabel("Ask for confirmation").check();
  await axe(page);
  await drawer.getByRole("button", { name: "Save" }).click();
  await expect(page.getByRole("heading", { name: "Mark done" })).toBeVisible();

  // One operation after the trigger.
  await page.getByRole("button", { name: "Add operation" }).click();
  const opDrawer = page.getByRole("dialog", { name: "Add operation" });
  await opDrawer.getByLabel("Name").fill("Set status");
  await choose(opDrawer.getByLabel("Type"), { label: "Update data" });
  await choose(opDrawer.getByLabel("Collection"), "e2e_tasks");
  await choose(opDrawer.getByLabel("Permissions"), { label: "Full access" });
  await opDrawer.getByLabel("Keys").fill("{{ $trigger.body.keys }}");
  await opDrawer.getByLabel("Payload").fill(`{"status": "done"}`);
  await axe(page);
  await opDrawer.getByRole("button", { name: "Save" }).click();
  const canvas = page.getByRole("region", { name: "Automation canvas" });
  await expect(canvas.getByRole("button", { name: "Edit operation Set status" })).toBeVisible();
  await axe(page);
  if (shots) await page.screenshot({ path: `${shots}/flow.png` });

  // Run it from the item, with confirmation.
  await page.goto("/admin/content/e2e_tasks/1");
  await page.getByText("Automations", { exact: true }).click();
  await page.getByRole("button", { name: "Mark done" }).click();
  const confirm = page.getByRole("alertdialog").or(page.getByRole("dialog", { name: "Run Mark done?" }));
  await confirm.getByRole("button", { name: "Run automation" }).click();
  await expect(page.getByText("Mark done finished.")).toBeVisible();
  expect((await api(page, "GET", "/items/e2e_tasks/1?fields=status")).status).toBe("done");
  await expect(page.getByLabel(/^Status/)).toHaveValue("done"); // live update

  // The run log.
  const [flow] = await api(page, "GET", `/flows?filter=${encodeURIComponent(JSON.stringify({ name: { _eq: "Mark done" } }))}`);
  await page.goto(`/admin/settings/flows/${flow.id}`);
  const runs = page.getByRole("list", { name: "Runs" });
  await expect(runs).toContainText("Succeeded");
  await runs.getByRole("button").first().click();
  const log = page.getByRole("dialog", { name: /^Run \d+/ });
  await expect(log.getByRole("list", { name: "Steps" })).toContainText("set_status");
  await axe(page);
});

test("a blocking flow stops a save in the editor", async ({ page }) => {
  await signIn(page, "/admin/content/e2e_tasks/1");
  const flow = await api(page, "POST", "/flows", { name: "No shouting", trigger: "event", status: "active",
    options: { type: "filter", scope: ["items.update"], collections: ["e2e_tasks"] } });
  const check = await api(page, "POST", "/operations", { flow: flow.id, key: "check", type: "condition",
    options: { filter: { $trigger: { payload: { title: { _ncontains: "!" } } } } } });
  const stop = await api(page, "POST", "/operations", { flow: flow.id, key: "stop", type: "throw-error",
    options: { status: 422, code: "no_shouting", message: "Titles can't contain exclamation marks." } });
  await api(page, "PATCH", `/operations/${check.id}`, { reject: stop.id });
  await api(page, "PATCH", `/flows/${flow.id}`, { operation: check.id });

  await page.reload();
  await page.getByLabel(/^Title/).fill("Write the report!");
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page.getByRole("alert")).toContainText("Titles can't contain exclamation marks.");
  await expect(page.getByLabel(/^Title/)).toHaveValue("Write the report!"); // input kept
  expect((await api(page, "GET", "/items/e2e_tasks/1?fields=title")).title).toBe("Write the report");
});
