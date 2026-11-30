import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { choose } from "./select.ts";

const admin = { email: process.env.E2E_ADMIN_EMAIL!, password: process.env.E2E_ADMIN_PASSWORD! };
const editor = { email: process.env.E2E_EDITOR_EMAIL!, password: process.env.E2E_EDITOR_PASSWORD! };
const apiOnly = { email: process.env.E2E_API_EMAIL!, password: process.env.E2E_API_PASSWORD! };
const shots = process.env.SCREENSHOTS;

async function signIn(page: Page, who: { email: string; password: string }, path = "/admin") {
  await page.goto(path);
  await expect(page.getByRole("heading", { name: "Sign in" })).toBeVisible();
  await page.getByLabel("Email").fill(who.email);
  await page.getByLabel("Password").fill(who.password);
  await page.getByRole("button", { name: "Sign in" }).click();
}

async function axe(page: Page) {
  // Playwright's Firefox build crashes inside axe on some pages (a browser
  // bug, see OPERATIONS.md); axe runs in Chromium and WebKit.
  if (page.context().browser()?.browserType().name() === "firefox") return;
  // Drawers fade in; scan once animations finish.
  await page.waitForFunction(() => document.getAnimations().every(a => a.playState !== "running"));
  const result = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21aa", "wcag22aa"]).analyze();
  expect(result.violations.map(v => `${v.id}: ${v.nodes.map(n => n.target.join(" ") + " " + (n.failureSummary ?? "").replace(/\s+/g, " ")).join(", ")}`)).toEqual([]);
}

test("sign-in combinations: local only, SSO only, both", async ({ page }) => {
  const options = (body: unknown) => page.route("**/api/v1/auth", r => r.fulfill({ json: { meta: { requestId: "x" }, data: body, error: null } }));
  await page.goto("/admin/login");
  await expect(page.getByLabel("Email")).toBeVisible();
  await expect(page.getByRole("link", { name: /Sign in with/ })).toHaveCount(0);
  await axe(page);
  if (shots) await page.screenshot({ path: `${shots}/login-local.png` });

  await options({ providers: [{ name: "harbor", label: "Harbor ID", icon: "key", driver: "oidc" }], disableDefault: true });
  await page.reload();
  const sso = page.getByRole("link", { name: "Sign in with Harbor ID" });
  await expect(sso).toBeVisible();
  await expect(sso).toHaveAttribute("href", "/api/v1/auth/login/harbor?redirect=%2Fadmin%2Fcontent");
  await expect(page.getByLabel("Email")).toHaveCount(0);
  await expect(page.getByText("or", { exact: true })).toHaveCount(0);

  await page.unroute("**/api/v1/auth");
  await options({ providers: [{ name: "harbor", label: "Harbor ID", icon: "key", driver: "oidc" }], disableDefault: false });
  await page.reload();
  await expect(page.getByRole("link", { name: "Sign in with Harbor ID" })).toBeVisible();
  await expect(page.getByText("or", { exact: true })).toBeVisible();
  await expect(page.getByLabel("Email")).toBeVisible();
  await axe(page);
  if (shots) await page.screenshot({ path: `${shots}/login-both.png` });
});

test("wrong password keeps the email and explains", async ({ page }) => {
  await signIn(page, { email: admin.email, password: "not the password" });
  await expect(page.getByRole("alert")).toContainText("don't match an active account");
  await expect(page.getByLabel("Email")).toHaveValue(admin.email);
  await axe(page); // with the error showing
});

test("an SSO error from the callback is shown", async ({ page }) => {
  await page.goto("/admin/login?error=invalid_state");
  await expect(page.getByRole("alert")).toContainText("expired or was already used");
});

test("the shell passes axe in light and dark, and keyboard reaches every zone", async ({ page }) => {
  // WebKit, like Safari, reaches links with Option+Tab.
  const tab = page.context().browser()?.browserType().name() === "webkit" ? "Alt+Tab" : "Tab";
  await signIn(page, admin, "/admin/content");
  await expect(page.getByRole("heading", { level: 1, name: "Content" })).toBeVisible();
  const nav = page.getByRole("navigation", { name: "Collections" });
  await expect(nav.getByRole("link", { name: "News posts", exact: true })).toBeVisible();
  await axe(page);
  if (shots) await page.screenshot({ path: `${shots}/shell-light.png` });

  // Skip links, then every zone by Tab.
  await page.reload();
  await expect(page.getByRole("heading", { level: 1, name: "Content" })).toBeVisible();
  await page.keyboard.press(tab);
  await expect(page.getByRole("link", { name: "Skip to content" })).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(page.locator("#main")).toBeFocused();
  // Start the sweep from the top (Firefox keeps its focus starting point at #main).
  await page.reload();
  await expect(page.getByRole("heading", { level: 1, name: "Content" })).toBeVisible();
  await page.locator("body").focus();
  const reached = new Set<string>();
  for (let i = 0; i < 80; i++) {
    await page.keyboard.press(tab);
    const zone = await page.evaluate(() => {
      const el = document.activeElement;
      return el?.closest(".rail") ? "rail" : el?.closest(".nav") ? "nav" : el?.closest(".header") ? "header" : el?.closest(".sidebar") ? "sidebar" : el?.closest(".main") ? "main" : "other";
    });
    reached.add(zone);
  }
  for (const zone of ["rail", "nav", "header"]) expect(reached).toContain(zone);
  // A page without context sections has no sidebar; a collection page has one,
  // and it is the last zone in tab order.
  await expect(page.locator(".sidebar")).toHaveCount(0);
  await page.goto("/admin/content/news_posts");
  await expect(page.getByRole("heading", { level: 1, name: "News posts" })).toBeVisible();
  await expect(page.getByRole("complementary", { name: "Context sidebar" })).toBeVisible();
  await page.locator("body").focus();
  let inSidebar = false;
  for (let i = 0; i < 10 && !inSidebar; i++) {
    await page.keyboard.press("Shift+Tab");
    inSidebar = await page.evaluate(() => !!document.activeElement?.closest(".sidebar"));
  }
  expect(inSidebar).toBe(true);
  await page.goto("/admin/content");
  await expect(page.getByRole("heading", { level: 1, name: "Content" })).toBeVisible();

  await page.emulateMedia({ colorScheme: "dark" });
  await page.evaluate(() => window.dispatchEvent(new Event("resize")));
  await expect.poll(() => page.evaluate(() => getComputedStyle(document.body).backgroundColor)).toBe("rgb(9, 9, 11)");
  await axe(page);
  // Text on primary fills switches to the dark panel color in dark mode.
  expect(await page.locator(".rail-logo").evaluate(el => getComputedStyle(el).color)).toBe("rgb(17, 17, 20)");
  if (shots) await page.screenshot({ path: `${shots}/shell-dark.png` });
});

test("opening a collection and the folder tree", async ({ page }) => {
  await signIn(page, admin, "/admin/content");
  await page.getByRole("navigation", { name: "Collections" }).getByRole("link", { name: "News posts", exact: true }).click();
  await expect(page).toHaveURL(/\/admin\/content\/news_posts$/);
  await expect(page.getByRole("heading", { level: 1, name: "News posts" })).toBeVisible();
  await expect(page.getByRole("link", { name: "News posts", exact: true })).toHaveAttribute("aria-current", "page");
  await page.getByLabel("Search collections").fill("coupon");
  await expect(page.getByRole("navigation", { name: "Collections" }).locator(".tree a .label")).toHaveText(["Shop coupons"]);
});

test("the contrast guard adjusts a mid red and reports the pairs", async ({ page }) => {
  await signIn(page, admin, "/admin/settings/appearance");
  await expect(page.getByRole("heading", { level: 1, name: "Appearance" })).toBeVisible();
  await page.getByLabel("Project color", { exact: true }).fill("#E5383B");
  await expect(page.getByRole("heading", { name: "Adjusted for contrast" })).toBeVisible();
  await expect(page.getByText("#DE3035").first()).toBeVisible();
  await axe(page);
  if (shots) await page.screenshot({ path: `${shots}/appearance.png`, fullPage: true });
  await page.getByRole("button", { name: "Save" }).click();
  await expect(page.getByText("Saved.")).toBeVisible();
  // Buttons use the guarded shade; the brand color stays for decoration.
  const fill = await page.evaluate(() => getComputedStyle(document.documentElement).getPropertyValue("--theme--primary-fill").trim());
  expect(fill).toBe("#DE3035");
  // Turning the guard off needs a confirmation.
  await page.getByRole("checkbox", { name: /Contrast guard/ }).uncheck();
  await page.getByRole("button", { name: "Save" }).click();
  await expect(page.getByRole("alert")).toContainText("Confirm");
  await page.getByRole("checkbox", { name: /Contrast guard/ }).check();
  await page.getByLabel("Project color", { exact: true }).fill("#2F5BEA");
  await page.getByRole("button", { name: "Save" }).click();
  await expect(page.getByText("Saved.")).toBeVisible();
});

test("a studio user without admin access", async ({ page }) => {
  await signIn(page, editor, "/admin/content");
  await expect(page.getByRole("heading", { level: 1, name: "Content" })).toBeVisible();
  await expect(page.getByRole("link", { name: "Settings" })).toHaveCount(0);
  await page.goto("/admin/settings/appearance");
  await expect(page.getByText("Only administrators can open settings.")).toBeVisible();
});

test("account preferences: dark appearance and Indonesian", async ({ page }) => {
  await signIn(page, editor, "/admin/account");
  // The select's listbox open passes axe too.
  await page.getByLabel("Appearance").click();
  await expect(page.getByRole("listbox")).toBeVisible();
  await axe(page);
  await page.keyboard.press("Escape");
  await expect(page.getByRole("listbox")).toBeHidden();
  await choose(page.getByLabel("Appearance"), "dark");
  await choose(page.getByLabel("Language"), "id-ID");
  await page.getByRole("button", { name: "Save" }).click();
  await expect(page.locator("html")).toHaveAttribute("data-appearance", "dark");
  await expect(page.getByRole("link", { name: "Konten", exact: true })).toBeVisible();
  await axe(page);
  // Back to the defaults.
  await choose(page.getByLabel(/Appearance|Tampilan/), "");
  await choose(page.getByLabel(/Language|Bahasa/), "");
  await page.getByRole("button", { name: /Save|Simpan/ }).click();
  await expect(page.locator("html")).not.toHaveAttribute("data-appearance", "dark");
});

test("an API-only account can't use the studio", async ({ page }) => {
  await signIn(page, apiOnly);
  await expect(page.getByRole("alert")).toContainText("not the studio");
});

test("sign out and protected pages", async ({ page }) => {
  await signIn(page, admin, "/admin/settings/project");
  await expect(page.getByRole("heading", { level: 1, name: "Project" })).toBeVisible();
  await page.getByRole("button", { name: "Your account" }).click();
  await page.getByRole("menuitem", { name: "Sign out" }).click();
  await expect(page).toHaveURL(/\/admin\/login/);
  await page.goto("/admin/settings/project");
  await expect(page).toHaveURL(/\/admin\/login\?redirect=%2Fadmin%2Fsettings%2Fproject/);
});

test("narrow screens: navigation overlay and bottom bar", async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 800 });
  await signIn(page, admin, "/admin/content");
  const nav = page.locator("#navigation");
  await expect(nav).toBeHidden();
  await page.getByRole("button", { name: "Open navigation" }).click();
  await expect(nav).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(nav).toBeHidden();
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth);
  expect(overflow).toBe(false);
  await axe(page);
  if (shots) await page.screenshot({ path: `${shots}/mobile.png` });
});
