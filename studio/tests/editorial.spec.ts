import { expect, test, type Page } from "@playwright/test";

const editor = { email: process.env.E2E_EDITOR_EMAIL ?? "", password: process.env.E2E_EDITOR_PASSWORD ?? "" };
const publisher = { email: process.env.E2E_PUBLISHER_EMAIL ?? "", password: process.env.E2E_PUBLISHER_PASSWORD ?? "" };

test.beforeAll(() => {
  if (!editor.email || !editor.password || !publisher.email || !publisher.password) throw new Error("Set editor and publisher E2E credentials.");
});

async function signIn(page: Page, account: typeof editor) {
  const panel = page.getByRole("region", { name: "Account" });
  await panel.getByRole("textbox", { name: "Email" }).fill(account.email);
  await panel.getByLabel("Password").fill(account.password);
  await panel.getByLabel("Password").press("Enter");
  await expect(panel.getByRole("button", { name: "Sign out" })).toBeVisible();
}

async function openArticle(page: Page, title: string) {
  const browser = page.getByRole("region", { name: "Browse content" });
  await browser.getByRole("button", { name: "Articles", exact: true }).click();
  await expect(browser.getByRole("button", { name: title, exact: true }).first()).toBeVisible();
  await browser.getByRole("button", { name: title, exact: true }).first().click();
  await expect(browser.getByRole("complementary", { name: "Preview" })).toBeVisible();
  return browser;
}

test("editor saves privately and publisher explicitly publishes and unpublishes", async ({ page, request }) => {
  await page.goto("/");
  await signIn(page, editor);
  const browser = await openArticle(page, "Winter notes");
  const create = page.waitForResponse(response => response.url().includes("/api/v1/studio/articles/drafts") && response.request().method() === "POST");
  await browser.getByRole("button", { name: "Edit private draft" }).click();
  const draft = (await (await create).json()).data as { businessId: string; revision: number };
  const nextTitle = `Studio draft ${Date.now()}`;
  const editorPanel = browser.getByRole("region", { name: "Edit private draft" });
  await editorPanel.getByLabel("Article title").fill(nextTitle);
  await editorPanel.getByRole("button", { name: "Save draft" }).click();
  await expect(editorPanel.getByRole("status")).toContainText(/Draft revision \d+ saved/);
  expect((await request.get(`/api/v1/items/articles/${draft.businessId}`)).status()).toBe(200);
  expect((await (await request.get(`/api/v1/items/articles/${draft.businessId}`)).json()).data.title).toBe("Winter notes");

  await page.getByRole("region", { name: "Account" }).getByRole("button", { name: "Sign out" }).click();
  await signIn(page, publisher);
  const publisherBrowser = await openArticle(page, "Winter notes");
  await publisherBrowser.getByRole("button", { name: "Edit private draft" }).click();
  const publisherPanel = publisherBrowser.getByRole("region", { name: "Edit private draft" });
  await publisherPanel.getByRole("button", { name: /Publish revision/ }).click();
  const dialog = page.getByRole("dialog", { name: "Publish this revision?" });
  await dialog.getByRole("button", { name: "Confirm publish" }).click();
  await expect(publisherPanel.getByRole("status")).toContainText("is live");
  expect((await (await request.get(`/api/v1/items/articles/${draft.businessId}`)).json()).data.title).toBe(nextTitle);

  await publisherPanel.getByRole("button", { name: "Unpublish" }).click();
  await page.getByRole("dialog", { name: "Unpublish this item?" }).getByRole("button", { name: "Confirm unpublish" }).click();
  await expect(publisherPanel.getByRole("status")).toContainText("no longer publicly visible");
  expect((await request.get(`/api/v1/items/articles/${draft.businessId}`)).status()).toBe(404);

  await publisherPanel.getByRole("button", { name: /Publish revision/ }).click();
  await page.getByRole("dialog", { name: "Publish this revision?" }).getByRole("button", { name: "Confirm publish" }).click();
  await expect(publisherPanel.getByRole("status")).toContainText("is live");

  await publisherPanel.getByLabel("Article title").fill("Winter notes");
  await publisherPanel.getByRole("button", { name: "Save draft" }).click();
  await expect(publisherPanel.getByRole("status")).toContainText(/Draft revision \d+ saved/);
  await publisherPanel.getByRole("button", { name: /Publish revision/ }).click();
  await page.getByRole("dialog", { name: "Publish this revision?" }).getByRole("button", { name: "Confirm publish" }).click();
  await expect(publisherPanel.getByRole("status")).toContainText("is live");
});
