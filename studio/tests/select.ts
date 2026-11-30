// The studio draws its own selects: a button that opens a listbox. This picks
// an option the way a person does, by its value or by its visible label.
import { expect, type Locator } from "@playwright/test";

export async function choose(trigger: Locator, option: string | { label: string }) {
  await trigger.click();
  const listbox = trigger.page().getByRole("listbox");
  await expect(listbox).toBeVisible();
  const item = typeof option === "string"
    ? listbox.locator(`[role="option"][data-value="${option.replace(/"/g, '\\"')}"]`)
    : listbox.getByRole("option", { name: option.label, exact: true });
  await item.click();
  await expect(listbox).toBeHidden();
}
