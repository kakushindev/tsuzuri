import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Browser, type Page } from "@playwright/test";
import { choose } from "./select.ts";
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";

const admin = { email: process.env.E2E_ADMIN_EMAIL!, password: process.env.E2E_ADMIN_PASSWORD! };
const mailDir = process.env.E2E_MAIL_DIR!;
const shots = process.env.SCREENSHOTS;

async function signIn(page: Page, who: { email: string; password: string }, path: string) {
  await page.goto(path);
  await page.getByLabel("Email").fill(who.email);
  await page.getByLabel("Password", { exact: true }).fill(who.password);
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

/** The newest email to an address, from the file mail transport. */
async function mailTo(address: string): Promise<{ Subject: string; Text: string }> {
  for (let i = 0; i < 50; i++) {
    const files = readdirSync(mailDir).sort().reverse();
    for (const f of files) {
      const m = JSON.parse(readFileSync(join(mailDir, f), "utf8"));
      if (m.To === address) return m;
    }
    await new Promise(r => setTimeout(r, 100));
  }
  throw new Error(`no mail to ${address}`);
}

async function newPage(browser: Browser) {
  const ctx = await browser.newContext();
  return { page: await ctx.newPage(), close: () => ctx.close() };
}

test.describe.configure({ mode: "serial" });

test("revisions: timeline, compare and restore", async ({ page }) => {
  await signIn(page, admin, "/admin/content");
  const pk = { field: "id", type: "integer", meta: { hidden: true }, schema: { is_primary_key: true, has_auto_increment: true } };
  await api(page, "POST", "/collections", { collection: "e2e_notes", meta: { display_template: "{{title}}" }, schema: {}, fields: [pk,
    { field: "title", type: "string", meta: { interface: "input" } }, { field: "body", type: "text", meta: { interface: "input-multiline" } }] });
  await api(page, "POST", "/items/e2e_notes", { title: "First draft", body: "Hello" });
  await page.goto("/admin/content/e2e_notes/1");
  await page.getByLabel(/^Title/).fill("Second draft");
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page.getByText("Saved.")).toBeVisible();

  await page.getByText("Revisions", { exact: true }).click();
  const timeline = page.getByRole("complementary", { name: "Context sidebar" });
  await expect(timeline.getByText("Updated 1 fields")).toBeVisible();
  await expect(timeline.getByText("Created")).toBeVisible();
  await timeline.getByText("Created").click();
  const modal = page.getByRole("dialog", { name: "Compare revisions" });
  await expect(modal).toContainText("First draft");
  await axe(page);
  if (shots) await page.screenshot({ path: `${shots}/compare.png` });
  await modal.getByRole("button", { name: "Restore selected fields" }).click();
  await expect(page.getByLabel(/^Title/)).toHaveValue("First draft");
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page.getByText("Saved.")).toBeVisible();
  expect((await api(page, "GET", "/items/e2e_notes/1?fields=title")).title).toBe("First draft");
});

test("comments with a mention notify the mentioned user", async ({ page, browser }) => {
  await signIn(page, admin, "/admin/content/e2e_notes/1");
  // A colleague who can read notes.
  const pol = await api(page, "POST", "/policies", { name: "Note readers", app_access: true });
  await api(page, "POST", "/permissions", { policy: pol.id, collection: "e2e_notes", action: "read", fields: ["*"] });
  const colleague = await api(page, "POST", "/users", { email: "colleague@example.com", password: "colleague password 1", first_name: "Cole" });
  await api(page, "POST", "/access", { user: colleague.id, policy: pol.id });

  await page.reload();
  await page.getByText("Comments", { exact: true }).click();
  await page.getByLabel("Leave a comment").fill("Can you check the intro?");
  await choose(page.getByLabel("Mention someone"), { label: "Cole" });
  await page.getByRole("button", { name: "Comment", exact: true }).click();
  await expect(page.getByRole("list", { name: "Comments" })).toContainText("Can you check the intro? @Cole");
  await axe(page);

  const other = await newPage(browser);
  await signIn(other.page, { email: "colleague@example.com", password: "colleague password 1" }, "/admin/content");
  const bell = other.page.getByRole("button", { name: /Notifications, 1 unread/ });
  await expect(bell).toBeVisible();
  await bell.click();
  const drawer = other.page.getByRole("dialog", { name: "Notifications" });
  await expect(drawer).toContainText("mentioned you");
  await axe(other.page);
  await drawer.getByRole("link", { name: "Open item" }).click();
  await expect(other.page).toHaveURL(/e2e_notes\/1$/);
  await expect(other.page.getByRole("button", { name: "Notifications", exact: true })).toBeVisible(); // read now
  await other.close();
});

test("share links: password, viewer, revoke", async ({ page, browser }) => {
  await signIn(page, admin, "/admin/content/e2e_notes/1");
  await page.getByText("Shares", { exact: true }).click();
  await page.getByLabel("Name", { exact: true }).fill("For the client");
  await page.getByLabel("Password (optional)").fill("client secret");
  await page.getByRole("button", { name: "Create share link" }).click();
  const list = page.getByRole("list", { name: "Share links" });
  await expect(list).toContainText("For the client");
  const shares = await api(page, "GET", "/items/e2e_notes/1/shares");
  const url = new URL(shares[0].url).pathname;

  const visitor = await newPage(browser);
  await visitor.page.goto(url);
  await expect(visitor.page.getByRole("heading", { name: "For the client" })).toBeVisible();
  await visitor.page.getByLabel("Password").fill("wrong");
  await visitor.page.getByRole("button", { name: "Open" }).click();
  await expect(visitor.page.getByRole("alert")).toContainText("doesn't open this share");
  await visitor.page.getByLabel("Password").fill("client secret");
  await visitor.page.getByRole("button", { name: "Open" }).click();
  await expect(visitor.page.getByText("First draft")).toBeVisible();
  await axe(visitor.page);
  if (shots) await visitor.page.screenshot({ path: `${shots}/share.png` });

  await list.getByRole("button", { name: "Revoke For the client" }).click();
  await expect(list).not.toContainText("For the client");
  await visitor.page.reload();
  await expect(visitor.page.getByRole("alert")).toContainText("doesn't exist");
  await visitor.close();
});

test("forgot password, reset, and an invitation", async ({ page, browser }) => {
  // Invite from the user directory.
  await signIn(page, admin, "/admin/users");
  await page.getByRole("button", { name: "Invite user" }).click();
  await page.getByRole("dialog").getByLabel("Email").fill("invitee@example.com");
  await page.getByRole("dialog").getByRole("button", { name: "Send invitation" }).click();
  await expect(page.getByRole("table", { name: "Users" })).toContainText("invitee@example.com");
  const invite = await mailTo("invitee@example.com");
  const inviteLink = new URL(/https?:\/\/\S+/.exec(invite.Text)![0]);

  const guest = await newPage(browser);
  await guest.page.goto(inviteLink.pathname + inviteLink.search);
  await guest.page.getByLabel("New password").fill("invitee password 1");
  await guest.page.getByLabel("Repeat the password").fill("invitee password 1");
  await axe(guest.page);
  await guest.page.getByRole("button", { name: "Save password" }).click();
  await expect(guest.page.getByText("Your account is ready.")).toBeVisible();

  // Forgot password from the sign-in page.
  await guest.page.goto("/admin/login");
  await guest.page.getByRole("link", { name: "Forgot your password?" }).click();
  await guest.page.getByLabel("Email").fill("invitee@example.com");
  await guest.page.getByRole("button", { name: "Send reset link" }).click();
  await expect(guest.page.getByText("we've sent it a link")).toBeVisible();
  const reset = await mailTo("invitee@example.com");
  expect(reset.Subject).toBe("Reset your password");
  const resetLink = new URL(/https?:\/\/\S+/.exec(reset.Text)![0]);
  await guest.page.goto(resetLink.pathname + resetLink.search);
  await guest.page.getByLabel("New password").fill("a brand new password 2");
  await guest.page.getByLabel("Repeat the password").fill("a brand new password 2");
  await guest.page.getByRole("button", { name: "Save password" }).click();
  await expect(guest.page.getByText("Your password is changed.")).toBeVisible();
  // The link works once.
  await guest.page.goto(resetLink.pathname + resetLink.search);
  await guest.page.getByLabel("New password").fill("yet another password 3");
  await guest.page.getByLabel("Repeat the password").fill("yet another password 3");
  await guest.page.getByRole("button", { name: "Save password" }).click();
  await expect(guest.page.getByRole("alert")).toContainText("invalid or was already used");
  await guest.close();
});

test("activity and the live system log", async ({ page }) => {
  await signIn(page, admin, "/admin/settings/activity");
  const table = page.getByRole("table", { name: "Activity" });
  await expect(table).toContainText("e2e_notes");
  await axe(page);
  await page.goto("/admin/settings/logs");
  await expect(page.getByRole("status").filter({ hasText: "Live" })).toBeVisible();
  await page.request.get("/api/v1/server/info");
  await expect(page.getByRole("log", { name: "Server logs" })).toContainText("/api/v1/*");
  await axe(page);
});

test("live updates and presence between two editors", async ({ page, browser }) => {
  await signIn(page, admin, "/admin/content/e2e_notes/1");
  await expect(page.getByLabel(/^Title/)).toHaveValue("First draft");
  // The colleague may edit notes now, so their fields take focus.
  const [pol] = await api(page, "GET", `/policies?filter=${encodeURIComponent(JSON.stringify({ name: { _eq: "Note readers" } }))}`);
  await api(page, "POST", "/permissions", { policy: pol.id, collection: "e2e_notes", action: "update", fields: ["*"] });

  const other = await newPage(browser);
  await signIn(other.page, { email: "colleague@example.com", password: "colleague password 1" }, "/admin/content/e2e_notes/1");
  await expect(other.page.getByLabel(/^Title/)).toHaveValue("First draft");

  // Each sees the other; focusing a field shows where they are.
  const viewers = page.getByRole("list", { name: "People viewing this item" });
  await expect(viewers).toContainText("Cole");
  await expect(other.page.getByRole("list", { name: "People viewing this item" })).toBeVisible();
  await other.page.getByLabel(/^Body/).focus();
  await expect(page.getByText("Editing now: Cole")).toBeVisible();
  // The field is softly locked until the user chooses to edit anyway.
  await expect(page.getByLabel(/^Body/)).toBeDisabled();
  await axe(page);
  await page.getByRole("button", { name: "Edit Body anyway" }).click();
  await expect(page.getByLabel(/^Body/)).toBeEnabled();
  if (shots) await page.screenshot({ path: `${shots}/presence.png` });

  // A save elsewhere refreshes an unedited form.
  await api(page, "PATCH", "/items/e2e_notes/1", { title: "Edited live" });
  await expect(other.page.getByLabel(/^Title/)).toHaveValue("Edited live");

  // The list picks up new items without a reload.
  await other.page.goto("/admin/content/e2e_notes");
  await expect(viewers).toHaveCount(0);
  await api(page, "POST", "/items/e2e_notes", { title: "Arrived live" });
  await expect(other.page.getByText("Arrived live")).toBeVisible();
  await other.close();

  // The project switch turns presence off.
  await api(page, "PATCH", "/settings", { collaborative_editing: false });
  await page.goto("/admin/settings/project");
  await expect(page.getByLabel("Collaborative editing")).not.toBeChecked();
  await api(page, "PATCH", "/settings", { collaborative_editing: true });
});
