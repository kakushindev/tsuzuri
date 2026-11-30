import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { createHash, randomBytes } from "node:crypto";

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

test.describe.configure({ mode: "serial" });

test("tokens: create one for MCP, see it once, revoke it", async ({ page }) => {
  await signIn(page, "/admin/account");
  await page.getByRole("button", { name: "Create token" }).click();
  const drawer = page.getByRole("dialog", { name: "Create token" });
  await drawer.getByLabel("Name").fill("Assistant");
  await drawer.getByLabel("MCP").check();
  await drawer.getByLabel("Read and write").check();
  await axe(page);
  await drawer.getByRole("button", { name: "Create token" }).click();
  const secret = page.getByRole("dialog", { name: "Assistant" });
  await expect(secret.getByLabel("Token")).toHaveValue(/^tsz_/);
  await expect(secret).toContainText("won't be shown again");
  await secret.getByRole("button", { name: "Close" }).click();
  const table = page.getByRole("table", { name: "Personal access tokens" });
  await expect(table).toContainText("Assistant");
  await expect(table).toContainText("MCP");
  await axe(page);
  await table.getByRole("button", { name: "Revoke Assistant" }).click();
  await page.getByRole("alertdialog").or(page.getByRole("dialog", { name: "Revoke Assistant?" })).getByRole("button", { name: "Revoke" }).click();
  await expect(table.getByRole("row", { name: /Assistant/ })).toContainText("Revoked");
});

test("MCP: switch it on, connect a client with OAuth, see its calls", async ({ page }) => {
  await signIn(page, "/admin/settings/mcp");
  await page.getByLabel("Enable the MCP server").check();
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page.getByText("Saved.")).toBeVisible();
  await expect(page.getByLabel("Server URL")).toHaveValue(/\/api\/v1\/mcp$/);
  await axe(page);

  // A client registers and sends the user to authorize.
  const callback = "http://localhost:9999/cb";
  const reg = await (await page.request.post("/api/v1/oauth/register", { data: { client_name: "Playwright client", redirect_uris: [callback] } })).json();
  const verifier = randomBytes(32).toString("base64url");
  const challenge = createHash("sha256").update(verifier).digest("base64url");
  await page.route("http://localhost:9999/**", route => route.fulfill({ body: "callback" }));
  const params = new URLSearchParams({ response_type: "code", client_id: reg.client_id, redirect_uri: callback, code_challenge: challenge,
    code_challenge_method: "S256", state: "s1" });
  await page.goto(`/api/v1/oauth/authorize?${params}`);
  await expect(page.getByRole("heading", { name: "Connect Playwright client" })).toBeVisible();
  await page.getByLabel("Read and write").check();
  await axe(page);
  if (shots) await page.screenshot({ path: `${shots}/oauth.png` });
  await page.getByRole("button", { name: "Approve" }).click();
  await page.waitForURL(/localhost:9999\/cb\?/);
  const back = new URL(page.url());
  expect(back.searchParams.get("state")).toBe("s1");
  const token = await (await page.request.post("/api/v1/oauth/token", { form: { grant_type: "authorization_code", code: back.searchParams.get("code")!,
    redirect_uri: callback, client_id: reg.client_id, code_verifier: verifier } })).json();
  expect(token.access_token).toMatch(/^tsz_/);

  // The client calls a tool; the call is logged.
  const rpc = await page.request.post("/api/v1/mcp", { headers: { Authorization: `Bearer ${token.access_token}`, Accept: "application/json, text/event-stream" },
    data: { jsonrpc: "2.0", id: 1, method: "tools/call", params: { name: "describe_schema", arguments: {} } } });
  expect(rpc.status()).toBe(200);
  await page.goto("/admin/settings/mcp");
  await expect(page.getByRole("table", { name: "Recent tool calls" })).toContainText("describe_schema");
  await page.goto("/admin/account");
  await expect(page.getByRole("table", { name: "Personal access tokens" })).toContainText("MCP · Playwright client");
});
