import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { choose } from "./select.ts";
import { createServer, type Server } from "node:http";
import type { AddressInfo } from "node:net";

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

// A scripted OpenAI-compatible endpoint: the real adapter talks to it.
function fakeModel(replies: unknown[]): Promise<{ server: Server; url: string; requests: unknown[] }> {
  const requests: unknown[] = [];
  const server = createServer((req, res) => {
    let body = "";
    req.on("data", c => { body += c; });
    req.on("end", () => {
      requests.push(JSON.parse(body));
      const message = replies.shift() ?? { role: "assistant", content: "(nothing scripted)" };
      res.setHeader("Content-Type", "application/json");
      res.end(JSON.stringify({ choices: [{ finish_reason: "stop", message }], usage: { prompt_tokens: 50, completion_tokens: 5 } }));
    });
  });
  return new Promise(resolve => server.listen(0, "127.0.0.1", () =>
    resolve({ server, url: `http://127.0.0.1:${(server.address() as AddressInfo).port}`, requests })));
}

test("the assistant proposes a change and only makes it after approval", async ({ page }) => {
  const model = await fakeModel([
    { role: "assistant", content: "I'll rename it.", tool_calls: [{ id: "call_1", type: "function",
      function: { name: "update_items", arguments: JSON.stringify({ collection: "e2e_ai_notes", id: "1", data: { title: "Renamed by the assistant" } }) } }] },
    { role: "assistant", content: "Done: note 1 is renamed." },
  ]);
  try {
    await signIn(page, "/admin/settings/ai");
    const pk = { field: "id", type: "integer", meta: { hidden: true }, schema: { is_primary_key: true, has_auto_increment: true } };
    await api(page, "POST", "/collections", { collection: "e2e_ai_notes", schema: {}, fields: [pk, { field: "title", type: "string", meta: { interface: "input" } }] });
    await api(page, "POST", "/items/e2e_ai_notes", { title: "Original title" });

    // Configure a provider and the assistant in the settings page.
    await page.reload();
    await page.getByRole("button", { name: "Add provider" }).click();
    const drawer = page.getByRole("dialog", { name: "Add provider" });
    await drawer.getByLabel("Name").fill("Local model");
    await choose(drawer.getByLabel("Kind"), "openai_compatible");
    await drawer.getByLabel("Base URL").fill(model.url);
    await drawer.getByLabel("API key").fill("not-a-real-key");
    await drawer.getByLabel("Allowed models").fill("local-1");
    await axe(page);
    await drawer.getByRole("button", { name: "Save" }).click();
    await expect(page.getByRole("list", { name: "Providers" })).toContainText("Key saved");
    await page.getByLabel("Turn on the assistant").check();
    await choose(page.getByLabel("Assistant provider"), { label: "Local model" });
    await choose(page.getByLabel("Assistant model"), "local-1");
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await expect(page.getByText("Saved.")).toBeVisible();
    await axe(page);

    // Ask for a change: it waits for approval.
    await page.goto("/admin/content/e2e_ai_notes");
    await expect(page.getByText("Original title")).toBeVisible();
    await page.getByRole("button", { name: "Assistant" }).click();
    const chat = page.getByRole("dialog", { name: "Assistant" });
    await expect(chat).toContainText("go to Local model (local-1)");
    await chat.getByLabel("Message the assistant").fill("Rename note 1");
    await chat.getByRole("button", { name: "Send" }).click();
    const proposal = chat.getByRole("table", { name: "Proposed changes" });
    await expect(proposal).toContainText("Original title");
    await expect(proposal).toContainText("Renamed by the assistant");
    await axe(page);
    if (shots) await page.screenshot({ path: `${shots}/assistant.png` });
    expect((await api(page, "GET", "/items/e2e_ai_notes/1")).title).toBe("Original title");

    await chat.getByRole("button", { name: "Approve" }).click();
    await expect(chat.getByRole("list", { name: "Conversation" })).toContainText("Done: note 1 is renamed.");
    expect((await api(page, "GET", "/items/e2e_ai_notes/1")).title).toBe("Renamed by the assistant");
    // The model got the tools and the user's request, never the key.
    expect(JSON.stringify(model.requests[0])).toContain("update_items");
    expect(JSON.stringify(model.requests)).not.toContain("not-a-real-key");
  } finally {
    model.server.close();
  }
});
