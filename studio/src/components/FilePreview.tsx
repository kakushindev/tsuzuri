// Seeing files: a preview sized for the screen it is on, and a full-screen
// lightbox to browse images one after another.
import { createEffect, createSignal, For, onCleanup, Show } from "solid-js";
import { Portal } from "@solidjs/web";
import { assetURL, fileIcon, formatSize, isImage, requestSize } from "../lib/files.ts";
import { lang, t } from "../lib/i18n.ts";
import { Icon } from "./Icon.tsx";

export type PreviewFile = { id: string; title?: string | null; filename_download?: string | null; type?: string | null; filesize?: number | string | null; width?: number | null; height?: number | null };

const nameOf = (f: PreviewFile) => f.title || f.filename_download || f.id;

/**
 * An image preview for a box about `size` CSS pixels across. A resized copy loads
 * first; if the server can't make one, the original is shown; if that fails too,
 * the type icon. `fit="contain"` shows the whole image at its own aspect ratio.
 */
export function FilePreview(props: { file: PreviewFile; size: number; class?: string; alt?: string; fit?: "cover" | "contain" }) {
  const [step, setStep] = createSignal(0);
  const [loaded, setLoaded] = createSignal(false);
  createEffect(() => props.file.id, () => { setStep(0); setLoaded(false); });
  const px = () => requestSize(props.size, props.file);
  const src = () => step() === 0
    ? assetURL(props.file.id, props.fit === "contain" ? { width: px(), height: px(), fit: "inside", format: "auto" } : { width: px(), height: px(), fit: "cover", format: "auto" })
    : assetURL(props.file.id);
  const ratio = () => (props.fit === "contain" && props.file.width && props.file.height ? `${props.file.width} / ${props.file.height}` : undefined);
  return (
    <span class={"file-preview " + (props.class ?? "")} data-loaded={loaded() ? "" : undefined} data-fit={props.fit ?? "cover"}>
      <Show when={isImage(props.file.type) && step() < 2} fallback={<Icon name={fileIcon(props.file.type)} />}>
        <img src={src()} alt={props.alt ?? ""} loading="lazy" decoding="async" style={{ "aspect-ratio": ratio() }}
          width={props.file.width ?? undefined} height={props.file.height ?? undefined}
          onLoad={() => setLoaded(true)} onError={() => { setLoaded(false); setStep(s => s + 1); }} />
      </Show>
    </span>
  );
}

/**
 * Full-screen viewer for the images in `files`, starting at `index`. Arrow keys or a
 * swipe browse, a click toggles 100% zoom, Escape closes. A strip of thumbnails at
 * the bottom jumps to any image; the next and previous images are fetched ahead.
 */
export function Lightbox(props: { files: PreviewFile[]; index: number; onClose: () => void }) {
  const images = () => props.files.filter(f => isImage(f.type));
  const [at, setAt] = createSignal(Math.max(0, images().findIndex(f => f.id === props.files[props.index]?.id)));
  const [zoom, setZoom] = createSignal(false);
  const [failed, setFailed] = createSignal(false);
  const [loading, setLoading] = createSignal(true);
  const file = () => images()[at()];
  const fitted = (f: PreviewFile) => {
    const box = Math.max(window.innerWidth, window.innerHeight);
    const px = requestSize(box, f);
    return assetURL(f.id, { width: px, height: px, fit: "inside", format: "auto" });
  };
  const show = (i: number) => {
    const n = images().length;
    if (!n) return;
    setAt(((i % n) + n) % n); setZoom(false); setFailed(false); setLoading(true);
  };
  const go = (by: number) => { if (images().length > 1) show(at() + by); };

  // Fetch the neighbours so browsing feels instant.
  createEffect(() => at(), i => {
    const n = images().length;
    for (const j of [i + 1, i - 1]) {
      const f = images()[((j % n) + n) % n];
      if (f && n > 1) { const img = new Image(); img.decoding = "async"; img.src = fitted(f); }
    }
    queueMicrotask(() => document.querySelector(`.lightbox-strip [data-index="${i}"]`)?.scrollIntoView({ block: "nearest", inline: "center", behavior: "smooth" }));
  });

  let dialog!: HTMLDivElement;
  const before = document.activeElement as HTMLElement | null;
  const key = (e: KeyboardEvent) => {
    if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); props.onClose(); }
    else if (e.key === "ArrowRight") { e.preventDefault(); go(1); }
    else if (e.key === "ArrowLeft") { e.preventDefault(); go(-1); }
    else if (e.key === "Tab") {
      const items = [...dialog.querySelectorAll<HTMLElement>("button, a[href]")];
      const first = items[0], last = items[items.length - 1];
      if (e.shiftKey && document.activeElement === first) { e.preventDefault(); last?.focus(); }
      else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first?.focus(); }
    }
  };
  window.addEventListener("keydown", key, true);
  const overflow = document.body.style.overflow;
  document.body.style.overflow = "hidden";
  onCleanup(() => { window.removeEventListener("keydown", key, true); document.body.style.overflow = overflow; before?.focus?.(); });

  // Swipe left or right to browse (touch only; a mouse drag does nothing).
  let sx = 0, sy = 0, touching = false;
  const down = (e: PointerEvent) => { if (e.pointerType !== "mouse" && !zoom()) { touching = true; sx = e.clientX; sy = e.clientY; } };
  const up = (e: PointerEvent) => {
    if (!touching) return;
    touching = false;
    const dx = e.clientX - sx, dy = e.clientY - sy;
    if (Math.abs(dx) > 48 && Math.abs(dx) > Math.abs(dy) * 1.5) go(dx < 0 ? 1 : -1);
  };

  return (
    <Portal>
      <div class="lightbox" role="dialog" aria-modal="true" aria-label={t("Image viewer")} ref={el => { dialog = el; queueMicrotask(() => el.querySelector<HTMLElement>(".lightbox-close")?.focus()); }}>
        <Show when={file()}>{f => (
          <>
            <div class="lightbox-bar">
              <div class="lightbox-title">
                <strong>{nameOf(f())}</strong>
                <span>{[f().width && f().height ? `${f().width} × ${f().height}` : "", formatSize(f().filesize, lang()), images().length > 1 ? `${at() + 1} / ${images().length}` : ""].filter(x => x && x !== "—").join(" · ")}</span>
              </div>
              <button type="button" class="lightbox-btn" aria-pressed={zoom() ? "true" : "false"} aria-label={zoom() ? t("Fit to screen") : t("View at full size")}
                title={zoom() ? t("Fit to screen") : t("View at full size")} onClick={() => { setZoom(z => !z); setLoading(true); }}><Icon name={zoom() ? "zoom_out" : "zoom_in"} /></button>
              <a class="lightbox-btn" href={assetURL(f().id)} target="_blank" rel="noopener" aria-label={t("Open the original")} title={t("Open the original")}><Icon name="open_in_new" /></a>
              <a class="lightbox-btn" href={assetURL(f().id, { download: "true" })} download aria-label={t("Download")} title={t("Download")}><Icon name="download" /></a>
              <button type="button" class="lightbox-btn lightbox-close" aria-label={t("Close")} title={t("Close (Esc)")} onClick={() => props.onClose()}><Icon name="close" /></button>
            </div>
            <div class="lightbox-stage" data-zoom={zoom() ? "" : undefined} data-loading={loading() ? "" : undefined}
              onPointerDown={down} onPointerUp={up} onPointerCancel={() => { touching = false; }}
              onClick={e => { if (e.target === e.currentTarget) props.onClose(); }}>
              <Show when={!failed()} fallback={<p class="lightbox-error">{t("This image can't be shown here. Download it to view it.")}</p>}>
                <img src={zoom() ? assetURL(f().id) : fitted(f())} alt={nameOf(f())} draggable={false}
                  width={f().width ?? undefined} height={f().height ?? undefined}
                  title={zoom() ? t("Click to fit the screen") : t("Click to view at full size")}
                  onLoad={() => setLoading(false)}
                  onClick={() => { setZoom(z => !z); setLoading(true); }}
                  onError={() => { if (!zoom()) { setZoom(true); } else { setFailed(true); setLoading(false); } }} />
              </Show>
              <span class="lightbox-spinner" aria-hidden="true" />
            </div>
            <Show when={images().length > 1}>
              <button type="button" class="lightbox-btn lightbox-nav" data-side="prev" aria-label={t("Previous image")} onClick={() => go(-1)}><Icon name="chevron_left" /></button>
              <button type="button" class="lightbox-btn lightbox-nav" data-side="next" aria-label={t("Next image")} onClick={() => go(1)}><Icon name="chevron_right" /></button>
              <div class="lightbox-strip" role="group" aria-label={t("All images")}>
                <For each={images()}>{(x, i) => (
                  <button type="button" class="strip-item" data-index={i()} aria-label={nameOf(x)} aria-current={i() === at() ? "true" : undefined} onClick={() => show(i())}>
                    <img src={assetURL(x.id, { width: requestSize(56, x), height: requestSize(56, x), fit: "cover", format: "auto" })} alt="" loading="lazy" decoding="async" draggable={false} />
                  </button>
                )}</For>
              </div>
            </Show>
          </>
        )}</Show>
      </div>
    </Portal>
  );
}
