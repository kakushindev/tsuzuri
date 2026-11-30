// Allowlist HTML sanitizer for the WYSIWYG interface. Stored HTML is shared
// between users, so it never reaches innerHTML unfiltered: unknown elements
// are unwrapped (scripts, styles and embeds dropped with their content),
// every attribute is removed except a safe href/src/alt/title, and URLs must
// be http(s), mailto or same-site paths.

const allowed = new Set(["P", "BR", "B", "STRONG", "I", "EM", "U", "S", "H1", "H2", "H3", "H4", "H5", "H6", "UL", "OL", "LI", "A",
  "BLOCKQUOTE", "CODE", "PRE", "IMG", "HR", "SPAN", "DIV", "SUB", "SUP", "TABLE", "THEAD", "TBODY", "TR", "TH", "TD"]);
const dropWithContent = new Set(["SCRIPT", "STYLE", "IFRAME", "OBJECT", "EMBED", "TEMPLATE", "NOSCRIPT", "SVG", "MATH", "LINK", "META", "FORM", "INPUT", "TEXTAREA", "SELECT", "BUTTON"]);

export function safeURL(raw: string): boolean {
  const v = raw.trim();
  if (/^\/(?!\/)/.test(v) || v.startsWith("#")) return true;
  try {
    const u = new URL(v);
    return ["http:", "https:", "mailto:"].includes(u.protocol);
  } catch {
    return false;
  }
}

function clean(node: Node, doc: Document) {
  for (const child of Array.from(node.childNodes)) {
    if (child.nodeType === Node.COMMENT_NODE) { child.remove(); continue; }
    if (child.nodeType !== Node.ELEMENT_NODE) continue;
    const el = child as Element;
    if (dropWithContent.has(el.tagName)) { el.remove(); continue; }
    clean(el, doc);
    if (!allowed.has(el.tagName)) {
      el.replaceWith(...Array.from(el.childNodes));
      continue;
    }
    for (const attr of Array.from(el.attributes)) {
      const keep = (el.tagName === "A" && attr.name === "href" && safeURL(attr.value)) ||
        (el.tagName === "IMG" && attr.name === "src" && safeURL(attr.value)) ||
        (el.tagName === "IMG" && attr.name === "alt") || attr.name === "title";
      if (!keep) el.removeAttribute(attr.name);
    }
    if (el.tagName === "A") { el.setAttribute("rel", "noopener noreferrer"); }
  }
}

export function sanitizeHTML(html: string): string {
  const doc = new DOMParser().parseFromString(`<body>${html}</body>`, "text/html");
  clean(doc.body, doc);
  return doc.body.innerHTML;
}
