import { createMemo, createSignal, For, Show } from "solid-js";
import { Icon } from "../components/Icon.tsx";
import { lang, t } from "../lib/i18n.ts";
import { BASE, location } from "../lib/router.ts";
import { collections } from "../lib/session.ts";

import { buildTree, label, type TreeNode } from "./treeLogic.ts";

function Node(props: { node: TreeNode; searching: boolean }) {
  const collapse = props.node.info.meta?.collapse ?? "open";
  const [open, setOpen] = createSignal(collapse !== "closed");
  const href = BASE + "/content/" + encodeURIComponent(props.node.info.collection);
  const current = () => location().split("?")[0].startsWith(href) ? "page" : undefined;
  const icon = props.node.info.meta?.icon ?? (props.node.folder ? "folder" : "label");
  const name = label(props.node.info.collection, props.node.info.meta?.translations, lang());
  const expanded = () => props.searching || open();
  return (
    <li>
      <Show when={props.node.folder} fallback={
        <a class="nav-item" href={href} aria-current={current()} title={name}>
          <Icon name={icon} /><span class="label">{name}</span>
        </a>
      }>
        <button type="button" class="nav-item" aria-expanded={(expanded()) ? "true" : "false"} disabled={collapse === "locked"}
          onClick={() => setOpen(o => !o)} title={name}>
          <Icon name={icon} /><span class="label">{name}</span>
          <Show when={collapse !== "locked"}><Icon name={expanded() ? "expand_less" : "expand_more"} /></Show>
        </button>
        <Show when={expanded()}>
          <ul><For each={props.node.children}>{c => <Node node={c} searching={props.searching} />}</For></ul>
        </Show>
      </Show>
    </li>
  );
}

export function ContentNav() {
  const [query, setQuery] = createSignal("");
  const tree = createMemo(() => buildTree(collections(), query()));
  return (
    <div class="flex flex-col">
      <div class="px-2 pt-2">
        <label class="sr-only" for="nav-search">{t("Search collections")}</label>
        <input id="nav-search" class="input input-compact" type="search" placeholder={t("Search collections") + "…"}
          value={query()} onInput={e => setQuery(e.currentTarget.value)} />
      </div>
      <Show when={tree().length > 0} fallback={<p class="px-4 text-fg-subdued">{t("No collections yet")}</p>}>
        <ul class="nav-list"><For each={tree()}>{n => <Node node={n} searching={query() !== ""} />}</For></ul>
      </Show>
    </div>
  );
}
