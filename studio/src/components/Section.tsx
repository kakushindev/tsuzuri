// One group on a settings page: a title, an optional line about it and an
// optional action, then its fields. Groups are divided by a hairline.
import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";

export function Section(props: { id: string; title: string; hint?: string; actions?: JSX.Element; children: JSX.Element }) {
  return (
    <section class="settings-section" aria-labelledby={props.id}>
      <div class="section-head">
        <h2 id={props.id}>{props.title}</h2>
        <Show when={props.actions}><span class="section-actions">{props.actions}</span></Show>
        <Show when={props.hint}><p>{props.hint}</p></Show>
      </div>
      {props.children}
    </section>
  );
}
