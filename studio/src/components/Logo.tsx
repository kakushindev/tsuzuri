import { Show } from "solid-js";
import { assetURL } from "../lib/files.ts";
import { project } from "../lib/session.ts";

/** The Tsuzuri mark (BRAND.md §2): a T drawn as one thread that loops and ends in a stitch. */
export function Mark(props: { size?: number }) {
  return (
    <svg class="mark" width={props.size ?? 28} height={props.size ?? 28} viewBox="0 0 24 24" fill="none" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
      <rect class="mark-tile" width="24" height="24" rx="5.3" />
      <path class="mark-thread" d="M7 7.75h10M12 7.75v5.5a3 3 0 1 0 3 3" stroke-width="1.9" />
      <path class="mark-stitch" d="M15 13.6v-1.5" stroke-width="1.9" />
    </svg>
  );
}

/** The project's own logo when it has one, the Tsuzuri mark otherwise. */
export function Logo(props: { size?: number }) {
  return (
    <Show when={project()?.project_logo} fallback={<Mark size={props.size} />}>
      {id => <img class="logo-image" src={assetURL(id())} alt="" width={props.size ?? 28} height={props.size ?? 28} />}
    </Show>
  );
}
