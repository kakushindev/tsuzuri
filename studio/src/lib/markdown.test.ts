import assert from "node:assert/strict";
import { test } from "node:test";
import { renderMarkdown } from "./markdown.ts";

test("headings, paragraphs and inline marks", () => {
  assert.equal(renderMarkdown("# Title"), "<h1>Title</h1>");
  assert.equal(renderMarkdown("one **two** *three* ~~four~~ `five`"),
    "<p>one <strong>two</strong> <em>three</em> <s>four</s> <code>five</code></p>");
  assert.equal(renderMarkdown("a\nb\n\nc"), "<p>a<br>b</p>\n<p>c</p>");
});

test("source HTML is escaped, also inside code", () => {
  assert.equal(renderMarkdown("<script>alert(1)</script>"), "<p>&lt;script&gt;alert(1)&lt;/script&gt;</p>");
  assert.equal(renderMarkdown("`<b>`"), "<p><code>&lt;b&gt;</code></p>");
  assert.equal(renderMarkdown("```\n<i>x</i>\n**no**\n```"), "<pre><code>&lt;i&gt;x&lt;/i&gt;\n**no**</code></pre>");
});

test("links and images cannot break out of their attribute", () => {
  assert.equal(renderMarkdown("[a](https://example.com)"), '<p><a href="https://example.com">a</a></p>');
  assert.equal(renderMarkdown('![x"y](/assets/1)'), '<p><img alt="x&quot;y" src="/assets/1"></p>');
});

test("lists: bulleted, numbered, nested and tasks", () => {
  assert.equal(renderMarkdown("- a\n- b"), "<ul><li>a</li><li>b</li></ul>");
  assert.equal(renderMarkdown("1. a\n2. b"), "<ol><li>a</li><li>b</li></ol>");
  assert.equal(renderMarkdown("- a\n  - b"), "<ul><li>a<ul><li>b</li></ul></li></ul>");
  assert.equal(renderMarkdown("- [x] done\n- [ ] todo"), "<ul><li>☑ done</li><li>☐ todo</li></ul>");
});

test("quotes, rules and tables", () => {
  assert.equal(renderMarkdown("> hi"), "<blockquote><p>hi</p></blockquote>");
  assert.equal(renderMarkdown("---"), "<hr>");
  assert.equal(renderMarkdown("| a | b |\n|---|---|\n| 1 | 2 |"),
    "<table><thead><tr><th>a</th><th>b</th></tr></thead><tbody><tr><td>1</td><td>2</td></tr></tbody></table>");
});

test("unusual input ends", () => {
  assert.equal(renderMarkdown(""), "");
  assert.equal(renderMarkdown("```\nopen"), "<pre><code>open</code></pre>");
  assert.equal(renderMarkdown("#nospace"), "<p>#nospace</p>");
});
