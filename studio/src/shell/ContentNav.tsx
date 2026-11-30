// The collection tree: groups (folders) with an icon tile and a chevron,
// their collections along a guide line, the current one highlighted. Open
// groups stay open across pages, and the groups above the current
// collection open on their own.
import { createEffect, createMemo, createSignal, For, Show } from "solid-js";
import { Icon } from "../components/Icon.tsx";
import { lang, t } from "../lib/i18n.ts";
import { isOpen, openAll, setOpen } from "../lib/navstate.ts";
import { BASE, location } from "../lib/router.ts";
import { collections } from "../lib/session.ts";

import { buildTree, label, type TreeNode } from "./treeLogic.ts";

// The search outlives the navigation pane, which remounts with each page.
const [query, setQuery] = createSignal("");

const currentCollection = () => {
  const m = /\/content\/([^/?]+)/.exec(location());
  return m ? decodeURIComponent(m[1]!) : undefined;
};

function Node(props: { node: TreeNode; searching: boolean; depth: number }) {
  const info = props.node.info;
  const collapse = info.meta?.collapse ?? "open";
  const id = "c:" + info.collection;
  const href = BASE + "/content/" + encodeURIComponent(info.collection);
  const name = label(info.collection, info.meta?.translations, lang());
  const icon = info.meta?.icon ?? (props.node.folder ? "folder" : "label");
  const tileColor = info.meta?.color ?? undefined;
  const expanded = () => props.searching || collapse === "locked" || isOpen(id, collapse !== "closed");
  const tile = () => (
    <span class="tree-tile" style={tileColor ? { "--tile": tileColor } : undefined} aria-hidden="true"><Icon name={icon} /></span>
  );
  return (
    <li>
      <Show when={props.node.folder} fallback={
        <a class="tree-item" href={href} aria-current={currentCollection() === info.collection ? "page" : undefined} title={name}>
          <Show when={props.depth === 0}>{tile()}</Show>
          <span class="label">{name}</span>
        </a>
      }>
        <button type="button" class="tree-group" data-depth={props.depth} aria-expanded={expanded() ? "true" : "false"}
          disabled={collapse === "locked"} onClick={() => setOpen(id, !expanded())} title={name}>
          <Show when={props.depth === 0}>{tile()}</Show>
          <span class="label">{name}</span>
          <Show when={collapse !== "locked"}><Icon name="expand_more" class="tree-chevron" /></Show>
        </button>
        <div class="tree-collapse" data-open={expanded() ? "true" : "false"} inert={!expanded() || undefined}>
          <ul class="tree-children">
            <For each={props.node.children}>{c => <Node node={c} searching={props.searching} depth={props.depth + 1} />}</For>
          </ul>
        </div>
      </Show>
    </li>
  );
}

export function ContentNav() {
  const tree = createMemo(() => buildTree(collections(), query()));
  // Open the groups above the collection being shown.
  createEffect(() => [currentCollection(), collections()] as const, ([current, list]) => {
    if (!current) return;
    const byName = new Map(list.map(c => [c.collection, c]));
    const ids: string[] = [];
    for (let g = byName.get(current)?.meta?.group; g; g = byName.get(g)?.meta?.group) ids.push("c:" + g);
    if (ids.length) openAll(ids);
  });
  return (
    <div class="flex flex-col min-w-0">
      <div class="nav-search">
        <label class="sr-only" for="nav-search">{t("Search collections")}</label>
        <Icon name="search" class="nav-search-icon" />
        <input id="nav-search" class="input input-compact" type="search" placeholder={t("Search collections") + "…"}
          value={query()} onInput={e => setQuery(e.currentTarget.value)} />
      </div>
      <Show when={tree().length > 0} fallback={<p class="px-4 text-fg-subdued">{t("No collections yet")}</p>}>
        <ul class="tree"><For each={tree()}>{n => <Node node={n} searching={query() !== ""} depth={0} />}</For></ul>
      </Show>
    </div>
  );
}
