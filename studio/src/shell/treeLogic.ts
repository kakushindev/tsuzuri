import type { CollectionInfo } from "../lib/session.ts";

export type TreeNode = { info: CollectionInfo; folder: boolean; children: TreeNode[] };

/** Builds the navigation tree: folders group collections via meta.group;
 *  hidden collections and empty folders are left out. */
export function buildTree(list: CollectionInfo[], query = ""): TreeNode[] {
  const q = query.trim().toLowerCase();
  const nodes = new Map<string, TreeNode>();
  for (const c of list) {
    if (c.meta?.hidden) continue;
    nodes.set(c.collection, { info: c, folder: c.schema === null, children: [] });
  }
  const roots: TreeNode[] = [];
  for (const n of nodes.values()) {
    const parent = n.info.meta?.group ? nodes.get(n.info.meta.group) : undefined;
    (parent ? parent.children : roots).push(n);
  }
  const order = (a: TreeNode, b: TreeNode) =>
    (a.info.meta?.sort ?? Infinity) - (b.info.meta?.sort ?? Infinity) || a.info.collection.localeCompare(b.info.collection);
  const prune = (list: TreeNode[]): TreeNode[] => list
    .map(n => ({ ...n, children: prune(n.children) }))
    .filter(n => (n.folder ? n.children.length > 0 : true) && (q === "" || n.children.length > 0 || label(n.info.collection, n.info.meta?.translations).toLowerCase().includes(q) || n.info.collection.toLowerCase().includes(q)))
    .sort(order);
  return prune(roots);
}

export function label(name: string, translations?: unknown, language = "en-US"): string {
  const list = Array.isArray(translations) ? (translations as Array<{ language: string; translation: string }>) : [];
  const hit = list.find(x => x.language === language) ?? list.find(x => x.language.split("-")[0] === language.split("-")[0]);
  if (hit?.translation) return hit.translation;
  return name.replace(/[_-]+/g, " ").replace(/^\w/, c => c.toUpperCase());
}

