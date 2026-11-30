import { createMemo, onSettled, Show } from "solid-js";
import { Notice } from "../components/Notice.tsx";
import { BrowseActions, BrowseBody, browseSidebar, useBrowse } from "./Browse.tsx";
import { ManualFlows } from "./Flows.tsx";
import { ItemActions, ItemForm, itemTitle, useItem } from "./Item.tsx";
import { Comments, Revisions, Shares } from "./Collab.tsx";
import { refreshSchema, schema } from "./DataModel.tsx";
import { contentPath } from "../lib/content.ts";
import { lang, t } from "../lib/i18n.ts";
import type { Collection, Schema } from "../lib/schema.ts";
import { collections } from "../lib/session.ts";
import { ContentNav } from "../shell/ContentNav.tsx";
import { Shell } from "../shell/Shell.tsx";
import { label } from "../shell/treeLogic.ts";

/** A collection's items, or one item (PRD CNT, EDT). Singletons open their form. */
export function ContentPage(props: { collection: string; id?: string; creating?: boolean }) {
  onSettled(() => { if (!schema()) void refreshSchema(); });
  const col = createMemo(() => schema()?.collections.find(c => c.collection === props.collection));
  const title = () => label(props.collection, collections().find(c => c.collection === props.collection)?.meta?.translations, lang());
  return (
    <Show when={schema() && col()} fallback={
      <Shell navLabel={t("Collections")} nav={<ContentNav />} crumb={t("Content")} title={title()}>
        <Show when={schema()} fallback={<div class="skeleton h-64" aria-busy="true" role="status"><span class="sr-only">{t("Loading…")}</span></div>}>
          <Notice kind="warning">{t("This collection doesn't exist or you can't read it.")}</Notice>
        </Show>
      </Shell>
    }>
      <Show when={!(props.id || props.creating || col()!.meta?.singleton)} fallback={<ItemView schema={schema()!} collection={col()!} id={props.id} title={title()} />}>
        <BrowseView schema={schema()!} collection={col()!} title={title()} />
      </Show>
    </Show>
  );
}

function BrowseView(props: { schema: Schema; collection: Collection; title: string }) {
  const b = useBrowse(() => props.schema, () => props.collection);
  return (
    <Shell navLabel={t("Collections")} nav={<ContentNav />} crumb={t("Content")} title={props.title}
      actions={<BrowseActions b={b} schema={props.schema} collection={props.collection} />}
      sidebar={browseSidebar(b, props.schema, props.collection)}>
      <BrowseBody b={b} schema={props.schema} collection={props.collection} />
    </Shell>
  );
}

function ItemView(props: { schema: Schema; collection: Collection; id?: string; title: string }) {
  const it = useItem(() => props.schema, () => props.collection, () => props.id);
  return (
    <Shell navLabel={t("Collections")} nav={<ContentNav />} crumb={`${t("Content")} › ${props.title}`} title={itemTitle(it, props.collection)}
      back={props.collection.meta?.singleton ? undefined : contentPath(props.collection.collection)}
      actions={<ItemActions it={it} collection={props.collection} />}
      sidebar={[...(it.isNew() || props.collection.meta?.singleton && !it.original()?.[it.pk()] ? [] : [
        { id: "revisions", icon: "change_history", title: t("Revisions"), body: (
          <Revisions schema={props.schema} collection={props.collection.collection} itemKey={String(props.id ?? it.original()?.[it.pk()])}
            reloadKey={it.revision()} onApply={v => it.setEdited(e => ({ ...e, ...v }))} />) },
        { id: "comments", icon: "chat", title: t("Comments"), body: <Comments collection={props.collection.collection} itemKey={String(props.id ?? it.original()?.[it.pk()])} /> },
        { id: "shares", icon: "share", title: t("Shares"), body: <Shares collection={props.collection.collection} itemKey={String(props.id ?? it.original()?.[it.pk()])} /> },
        { id: "flows", icon: "bolt", title: t("Flows"), body: <ManualFlows collection={props.collection.collection} keys={() => [String(props.id ?? it.original()?.[it.pk()])]} /> },
      ]), { id: "info", icon: "info", title: t("Information"), open: true, body: (
        <dl class="m-0 grid gap-2">
          <dt class="font-semibold">{t("Collection")}</dt><dd class="m-0"><code>{props.collection.collection}</code></dd>
          <Show when={!it.isNew()}><dt class="font-semibold">{t("Key")}</dt><dd class="m-0"><code>{String(it.original()?.[it.pk()] ?? "")}</code></dd></Show>
          <dt class="font-semibold">{t("Shortcuts")}</dt><dd class="m-0">{t("Ctrl or Cmd + S saves.")}</dd>
        </dl>
      ) }]}>
      <ItemForm it={it} schema={props.schema} collection={props.collection} />
    </Shell>
  );
}
