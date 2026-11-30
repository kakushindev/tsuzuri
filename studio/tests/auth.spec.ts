import { expect, test, type Locator, type Page } from "@playwright/test";

const editorEmail = process.env.E2E_EDITOR_EMAIL ?? "";
const editorPassword = process.env.E2E_EDITOR_PASSWORD ?? "";

test.beforeAll(() => {
  if (!editorEmail || !editorPassword) throw new Error("Set E2E_EDITOR_EMAIL and E2E_EDITOR_PASSWORD to an editor account.");
});

function panels(page: Page) {
  return {
    account: page.getByRole("region", { name: "Account" }),
    publicSchema: page.getByRole("region", { name: "Public collections" }),
    ownSchema: page.getByRole("region", { name: "Your collections" }),
  };
}

function field(collection: Locator, name: string): Locator {
  return collection.getByRole("listitem").filter({ has: collection.page().locator(".field-meta > code").getByText(name, { exact: true }) });
}

async function fieldNames(collection: Locator): Promise<string[]> {
  return (await collection.locator(".field-meta > code").allTextContents()).sort();
}

async function expectAnonymous(page: Page) {
  const { account, publicSchema } = panels(page);
  await expect(account.getByRole("button", { name: "Sign out" })).toHaveCount(0);
  await expect(account.getByRole("textbox", { name: "Email" })).toBeVisible();
  const articles = publicSchema.getByRole("article", { name: "Articles", exact: true });
  await expect(articles).toBeVisible();
  await expect.poll(() => fieldNames(articles)).toEqual(["id", "title"]);
  await expect(publicSchema).not.toContainText(/\bbody\b/i);
  await expect(publicSchema).not.toContainText("Writable");
}

async function signIn(page: Page, email: string, password: string) {
  const { account } = panels(page);
  await account.getByRole("textbox", { name: "Email" }).fill(email);
  await account.getByLabel("Password").fill(password);
  await account.getByLabel("Password").press("Enter");
}

test("a rejected sign-in announces the error and keeps the anonymous view", async ({ page }) => {
  const { account } = panels(page);
  await page.goto("/");
  await expect(account.getByRole("status")).toContainText("Not signed in");
  await expectAnonymous(page);

  // A fresh address per run keeps the per-email throttle away from the editor account and repeated runs.
  const rejected = page.waitForResponse(response =>
    new URL(response.url()).pathname === "/api/v1/session" && response.request().method() === "POST");
  await signIn(page, `nobody-${Date.now()}@example.com`, "not-the-right-password");
  expect((await rejected).status()).toBe(401);
  await expect(account.getByRole("status")).toHaveText("The email or password is incorrect.");
  await expect(account.getByRole("status")).toHaveAttribute("data-state", "error");
  await expect(account.getByLabel("Password")).toBeFocused();
  await expect(account.getByLabel("Password")).toHaveValue("");
  await expectAnonymous(page);
});

test("an editor signs in, keeps the session across reloads and signs out", async ({ page }) => {
  const { account, publicSchema, ownSchema } = panels(page);
  await page.goto("/");
  await expectAnonymous(page);

  await signIn(page, editorEmail, editorPassword);
  const identity = `Signed in as ${editorEmail.trim().toLowerCase()} (editor)`;
  await expect(account.getByRole("status")).toHaveText(`${identity}.`);
  await expect(account).toContainText(identity);
  const signOut = account.getByRole("button", { name: "Sign out" });
  await expect(signOut).toBeFocused();
  await expect(account.getByRole("textbox", { name: "Email" })).toHaveCount(0);

  async function expectEditorSchema() {
    await expect(publicSchema).toHaveCount(0);
    const articles = ownSchema.getByRole("article", { name: "Articles", exact: true });
    await expect(articles).toBeVisible();
    await expect.poll(() => fieldNames(articles)).toEqual(expect.arrayContaining(["id", "title", "body"]));
    for (const name of ["title", "body"]) await expect(field(articles, name)).toContainText("Writable");
    await expect(field(articles, "id")).not.toContainText("Writable");
    await expect(articles.getByText("Writable", { exact: true })).toHaveCount(2);
  }
  await expectEditorSchema();

  // The cookie survives a reload; identity and the CSRF token come back from GET /api/v1/session.
  await page.reload();
  await expect(account).toContainText(identity);
  await expectEditorSchema();

  const signedOut = page.waitForResponse(response =>
    new URL(response.url()).pathname === "/api/v1/session" && response.request().method() === "DELETE");
  await signOut.focus();
  await page.keyboard.press("Enter");
  expect((await signedOut).status()).toBe(200);
  await expect(account.getByRole("status")).toHaveText("Signed out. Showing public collections.");
  await expect(account.getByRole("textbox", { name: "Email" })).toBeFocused();
  await expect(ownSchema).toHaveCount(0);
  await expectAnonymous(page);

  // The server ended the session: a reload stays anonymous.
  await page.reload();
  await expect(account.getByRole("status")).toContainText("Not signed in");
  await expectAnonymous(page);
});
