import assert from "node:assert/strict";
import { test } from "node:test";
import { renderTemplate, show, templateFields, plainMarkdown } from "./display.ts";

test("templates", () => {
  assert.equal(renderTemplate("{{name}} · {{cluster.name}}", { name: "A", cluster: { name: "B" } }), "A · B");
  assert.equal(renderTemplate("{{labels.label.name}}", { labels: [{ label: { name: "x" } }, { label: { name: "y" } }] }), "x, y");
  assert.equal(renderTemplate("{{missing}} {{name}}", { name: "A" }), "A");
  assert.deepEqual(templateFields("{{name}} · {{cluster.name}}"), ["name", "cluster.name"]);
});

test("displays", () => {
  const status = { field: "status", type: "string", meta: { options: { choices: [{ text: "Published", value: "published", color: "#12805C" }] } } };
  assert.deepEqual(show(status, "published").labels, [{ text: "Published", color: "#12805C" }]);
  assert.equal(show(status, "draft").text, "draft");
  assert.equal(show({ field: "x", type: "string" }, null).text, "—");
  assert.equal(show({ field: "x", type: "boolean" }, true).text, "Yes");
  assert.equal(show({ field: "secret", type: "hash" }, "**********").text, "••••••••");
  assert.equal(show({ field: "brand", type: "integer" }, { name: "Acme" }, "{{name}}").text, "Acme");
  assert.equal(show({ field: "price", type: "decimal", meta: { display: "formatted-value", display_options: { prefix: "Rp " } } }, "10").text, "Rp 10");
  assert.equal(show({ field: "size", type: "bigInteger", meta: { display: "filesize" } }, "1500000").text, "1.5 MB");
});

test("formatted text is listed as plain words", () => {
  assert.equal(plainMarkdown("## Title\n\nSome **bold** and `code`:\n\n- one\n- [ ] two\n\n> [link](https://x.test)"), "Title Some bold and code: one two link");
  assert.equal(show({ field: "x", type: "text", meta: { interface: "input-rich-text-md" } }, "# Hi *there*").text, "Hi there");
  assert.equal(show({ field: "x", type: "text", meta: { interface: "input-rich-text-html" } }, "<p>Hi <b>there</b></p>").text, "Hi there");
});
