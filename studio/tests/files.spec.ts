import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { deflateSync } from "node:zlib";

const admin = { email: process.env.E2E_ADMIN_EMAIL!, password: process.env.E2E_ADMIN_PASSWORD! };
const shots = process.env.SCREENSHOTS;

async function signIn(page: Page, path: string) {
  await page.goto(path);
  await page.getByLabel("Email").fill(admin.email);
  await page.getByLabel("Password").fill(admin.password);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("heading", { level: 1 })).not.toHaveText("Sign in");
}

async function axe(page: Page) {
  // Playwright's Firefox build crashes inside axe on some pages (a browser
  // bug, see OPERATIONS.md); axe runs in Chromium and WebKit.
  if (page.context().browser()?.browserType().name() === "firefox") return;
  // Drawers fade in; scan once animations finish.
  await page.waitForFunction(() => document.getAnimations().every(a => a.playState !== "running"));
  const r = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21aa", "wcag22aa"]).analyze();
  expect(r.violations.map(v => `${v.id}: ${v.nodes.map(n => n.target.join(" ")).join(", ")}`)).toEqual([]);
}

/** A solid-color PNG, built by hand (no image libraries in tests). */
function png(w: number, h: number, rgb: [number, number, number]): Buffer {
  const crcTable = Array.from({ length: 256 }, (_, n) => { let c = n; for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1; return c >>> 0; });
  const crc = (b: Buffer) => { let c = 0xffffffff; for (const x of b) c = crcTable[(c ^ x) & 0xff] ^ (c >>> 8); return (c ^ 0xffffffff) >>> 0; };
  const chunk = (type: string, data: Buffer) => {
    const len = Buffer.alloc(4); len.writeUInt32BE(data.length);
    const td = Buffer.concat([Buffer.from(type), data]);
    const c = Buffer.alloc(4); c.writeUInt32BE(crc(td));
    return Buffer.concat([len, td, c]);
  };
  const ihdr = Buffer.alloc(13); ihdr.writeUInt32BE(w, 0); ihdr.writeUInt32BE(h, 4); ihdr[8] = 8; ihdr[9] = 2;
  const row = Buffer.concat([Buffer.from([0]), Buffer.from(Array.from({ length: w }, () => rgb).flat())]);
  const raw = Buffer.concat(Array.from({ length: h }, () => row));
  return Buffer.concat([Buffer.from("\x89PNG\r\n\x1a\n", "binary"), chunk("IHDR", ihdr), chunk("IDAT", deflateSync(raw)), chunk("IEND", Buffer.alloc(0))]);
}

test.describe.configure({ mode: "serial" });

test("the file library: folders, upload, preview, edit, replace, delete", async ({ page }) => {
  await signIn(page, "/admin/files");
  await expect(page.getByRole("heading", { level: 1, name: "File library" })).toBeVisible();
  await page.getByRole("button", { name: "Create folder" }).click();
  await page.getByRole("dialog").getByLabel("Name").fill("E2E uploads");
  await page.getByRole("dialog").getByRole("button", { name: "Save" }).click();
  await page.getByRole("navigation", { name: "Folders" }).getByRole("link", { name: "E2E uploads" }).click();
  await expect(page.getByText("No files here")).toBeVisible();

  await page.getByLabel("Upload files").setInputFiles([
    { name: "sunset.png", mimeType: "image/png", buffer: png(64, 48, [240, 120, 20]) },
    { name: "notes.txt", mimeType: "text/plain", buffer: Buffer.from("hello") },
  ]);
  const grid = page.getByRole("list", { name: "Files" });
  await expect(grid.getByRole("listitem")).toHaveCount(2);
  const thumb = grid.locator("img").first();
  await expect(thumb).toHaveJSProperty("complete", true);
  expect(await thumb.evaluate((img: HTMLImageElement) => img.naturalWidth)).toBeGreaterThan(0);
  await axe(page);
  if (shots) await page.screenshot({ path: `${shots}/files.png` });

  await grid.getByRole("button", { name: /Sunset/ }).click();
  const drawer = page.getByRole("dialog");
  await expect(drawer).toContainText("64 × 48");
  await drawer.getByLabel("Title").fill("Orange sunset");
  await axe(page);
  await drawer.getByRole("button", { name: "Save" }).click();
  await expect(grid).toContainText("Orange sunset");

  // Replace keeps the file (and its references) but changes the bytes.
  await grid.getByRole("button", { name: /Orange sunset/ }).click();
  await page.getByRole("dialog").getByLabel("Replace file").setInputFiles({ name: "wide.png", mimeType: "image/png", buffer: png(120, 40, [20, 120, 240]) });
  await page.getByRole("dialog").waitFor({ state: "detached" });
  await grid.getByRole("button", { name: /Orange sunset/ }).click();
  await expect(page.getByRole("dialog")).toContainText("120 × 40");

  await page.getByRole("dialog").getByRole("button", { name: "Delete" }).click();
  await page.getByRole("alertdialog").or(page.getByRole("dialog").last()).getByRole("button", { name: "Delete" }).last().click();
  await expect(grid.getByRole("listitem")).toHaveCount(1);
});

test("an image field uploads and shows its picture", async ({ page }) => {
  await signIn(page, "/admin/content");
  const origin = new URL(page.url()).origin;
  const call = (method: string, path: string, data: unknown) => page.request.fetch(`/api/v1${path}`, { method, data, headers: { Origin: origin } });
  expect((await call("POST", "/collections", { collection: "e2e_posters", schema: {}, fields: [
    { field: "id", type: "integer", meta: { hidden: true }, schema: { is_primary_key: true, has_auto_increment: true } },
    { field: "name", type: "string" },
    { field: "picture", type: "uuid", meta: { interface: "file-image", special: ["file"] } },
  ] })).status()).toBe(200);
  expect((await call("POST", "/relations", { collection: "e2e_posters", field: "picture", related_collection: "tsuzuri_files" })).status()).toBe(200);

  await page.goto("/admin/content/e2e_posters?create=1");
  await page.getByLabel("Name").fill("Concert");
  await page.getByRole("group", { name: "Picture" }).getByLabel("Upload a file").setInputFiles({ name: "poster.png", mimeType: "image/png", buffer: png(80, 120, [120, 20, 160]) });
  await expect(page.getByRole("group", { name: "Picture" })).toContainText("Poster");
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page).toHaveURL(/e2e_posters\/1$/);
  const img = page.getByRole("group", { name: "Picture" }).locator("img");
  await expect(img).toHaveJSProperty("complete", true);
  expect(await img.evaluate((i: HTMLImageElement) => i.naturalWidth)).toBeGreaterThan(0);
  await axe(page);
});
