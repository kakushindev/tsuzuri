// A small Markdown renderer for the Markdown interface's preview. The source
// is escaped first, so no HTML in it survives; callers still pass the result
// through sanitizeHTML before it reaches innerHTML.
//
// Covers: headings, paragraphs, bold, italic, strikethrough, inline code,
// fenced code, block quotes, bulleted, numbered and task lists, links,
// images, tables and rules.

const esc = (s: string) => s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");

function inline(text: string): string {
  // Code spans are lifted out first so their content is not formatted.
  const codes: string[] = [];
  let s = esc(text).replace(/`([^`\n]+)`/g, (_, c: string) => { codes.push(c); return `\u0000${codes.length - 1}\u0000`; });
  s = s
    .replace(/!\[([^\]]*)\]\(([^)\s]+)\)/g, (_, alt: string, src: string) => `<img alt="${alt}" src="${src}">`)
    .replace(/\[([^\]]+)\]\(([^)\s]+)\)/g, (_, label: string, href: string) => `<a href="${href}">${label}</a>`)
    .replace(/\*\*([^*\n]+)\*\*/g, "<strong>$1</strong>")
    .replace(/__([^_\n]+)__/g, "<strong>$1</strong>")
    .replace(/(^|[^*\w])\*([^*\n]+)\*(?!\w)/g, "$1<em>$2</em>")
    .replace(/(^|[^_\w])_([^_\n]+)_(?!\w)/g, "$1<em>$2</em>")
    .replace(/~~([^~\n]+)~~/g, "<s>$1</s>");
  return s.replace(/\u0000(\d+)\u0000/g, (_, i: string) => `<code>${codes[Number(i)]}</code>`);
}

const listItem = /^(\s*)([-*+]|\d+[.)])\s+(.*)$/;
const tableRow = (line: string) => line.trim().replace(/^\||\|$/g, "").split("|").map(c => c.trim());

export function renderMarkdown(source: string): string {
  const lines = source.replace(/\r\n?/g, "\n").split("\n");
  const out: string[] = [];
  let i = 0;
  while (i < lines.length) {
    const line = lines[i];
    if (!line.trim()) { i++; continue; }

    const fence = /^\s*(```|~~~)/.exec(line);
    if (fence) {
      const body: string[] = [];
      i++;
      while (i < lines.length && !lines[i].trim().startsWith(fence[1])) body.push(lines[i++]);
      i++;
      out.push(`<pre><code>${esc(body.join("\n"))}</code></pre>`);
      continue;
    }

    const heading = /^(#{1,6})\s+(.*?)\s*#*$/.exec(line);
    if (heading) { out.push(`<h${heading[1].length}>${inline(heading[2])}</h${heading[1].length}>`); i++; continue; }

    if (/^\s*([-*_])(\s*\1){2,}\s*$/.test(line)) { out.push("<hr>"); i++; continue; }

    if (/^\s*>/.test(line)) {
      const body: string[] = [];
      while (i < lines.length && /^\s*>/.test(lines[i])) body.push(lines[i++].replace(/^\s*>\s?/, ""));
      out.push(`<blockquote>${renderMarkdown(body.join("\n"))}</blockquote>`);
      continue;
    }

    if (line.includes("|") && i + 1 < lines.length && /^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$/.test(lines[i + 1])) {
      const head = tableRow(line);
      i += 2;
      const rows: string[][] = [];
      while (i < lines.length && lines[i].includes("|") && lines[i].trim()) rows.push(tableRow(lines[i++]));
      out.push(`<table><thead><tr>${head.map(c => `<th>${inline(c)}</th>`).join("")}</tr></thead><tbody>${
        rows.map(r => `<tr>${head.map((_, n) => `<td>${inline(r[n] ?? "")}</td>`).join("")}</tr>`).join("")}</tbody></table>`);
      continue;
    }

    const first = listItem.exec(line);
    if (first) {
      const ordered = /\d/.test(first[2]);
      const indent = first[1].length;
      const items: string[] = [];
      while (i < lines.length) {
        const m = listItem.exec(lines[i]);
        if (m && m[1].length === indent && /\d/.test(m[2]) === ordered) {
          // Deeper lines belong to this item and render as a nested block.
          const nested: string[] = [];
          let j = i + 1;
          while (j < lines.length && lines[j].trim() && /^\s+/.test(lines[j]) && lines[j].search(/\S/) > indent) nested.push(lines[j++]);
          const task = /^\[([ xX])\]\s+(.*)$/.exec(m[3]);
          const text = task ? `${task[1] === " " ? "☐" : "☑"} ${inline(task[2])}` : inline(m[3]);
          const width = nested.length ? Math.min(...nested.map(l => l.search(/\S/))) : 0;
          items.push(`<li>${text}${nested.length ? renderMarkdown(nested.map(l => l.slice(width)).join("\n")) : ""}</li>`);
          i = j;
        } else break;
      }
      out.push(ordered ? `<ol>${items.join("")}</ol>` : `<ul>${items.join("")}</ul>`);
      continue;
    }

    const para: string[] = [];
    while (i < lines.length && lines[i].trim() && !/^\s*(#{1,6}\s|>|```|~~~)/.test(lines[i]) && !listItem.test(lines[i])) para.push(lines[i++]);
    if (!para.length) para.push(lines[i++]); // a line no block claimed: keep it as text
    out.push(`<p>${para.map(inline).join("<br>")}</p>`);
  }
  return out.join("\n");
}
