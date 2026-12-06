import type { JSX } from "@solidjs/web";
import { Icon } from "./Icon.tsx";
import { t } from "../lib/i18n.ts";

const icons = { info: "info", success: "check_circle", warning: "warning", danger: "error" } as const;

export function Notice(props: { kind?: keyof typeof icons; children: JSX.Element; id?: string; live?: boolean }) {
  return (
    <div class="notice" data-kind={props.kind ?? "info"} id={props.id} role={props.live ? (props.kind === "danger" ? "alert" : "status") : undefined}>
      <Icon name={icons[props.kind ?? "info"]} />
      <div>{props.children}</div>
    </div>
  );
}

export function EmptyState(props: { icon: string; title: string; children?: JSX.Element; action?: JSX.Element }) {
  return (
    <div class="empty-state">
      <div class="bubble"><Icon name={props.icon} /></div>
      <h2>{props.title}</h2>
      <p class="text-fg-subdued max-w-md m-0">{props.children}</p>
      {props.action}
    </div>
  );
}

/** A placeholder in the shape of what is loading: rows for lists, fields for forms. */
export function Loading(props: { kind?: "rows" | "form"; count?: number }) {
  const n = () => Array.from({ length: props.count ?? (props.kind === "form" ? 4 : 6) });
  return (
    <div class="loading" data-kind={props.kind ?? "rows"} aria-busy="true" role="status">
      <span class="sr-only">{t("Loading…")}</span>
      {n().map(() => props.kind === "form"
        ? <div class="loading-field"><span class="skeleton" /><span class="skeleton" /></div>
        : <div class="loading-row"><span class="skeleton" /><span class="skeleton" /><span class="skeleton" /></div>)}
    </div>
  );
}
