import { createEffect, createMemo, createSignal, For, onSettled, Show } from "solid-js";
import { Confirm, Drawer } from "../components/Drawer.tsx";
import { Icon } from "../components/Icon.tsx";
import { SelectField, TextField } from "../components/Inputs.tsx";
import { EmptyState, Notice } from "../components/Notice.tsx";
import { ApiError, get, request } from "../lib/api.ts";
import { canWrite } from "../lib/content.ts";
import { assetURL, fileFields, fileIcon, formatSize, isImage, thumbURL, uploadFile, type FileRow, type Folder } from "../lib/files.ts";
import { lang, t } from "../lib/i18n.ts";
import { isOpen, openAll, setOpen } from "../lib/navstate.ts";
import { BASE, location } from "../lib/router.ts";

const errorText = (e: unknown) => (e instanceof ApiError ? e.message : e instanceof Error ? e.message : String(e));
const [folders, setFolders] = createSignal<Folder[]>([]);
const loadFolders = () => get<Folder[]>("/folders", { fields: "id,name,parent", sort: "name", limit: -1 }).then(setFolders, () => undefined);

export function currentFolder(): string | undefined {
  return new URL(location(), "http://x").searchParams.get("folder") ?? undefined;
}

/** Folder tree for the navigation pane. */
export function FilesNav() {
  onSettled(() => { void loadFolders(); });
  const [creating, setCreating] = createSignal(false);
  const [name, setName] = createSignal("");
  const [error, setError] = createSignal<string | undefined>();
  const children = (parent: string | null) => folders().filter(f => f.parent === parent);
  // Open the folders above the current one.
  createEffect(() => [currentFolder(), folders()] as const, ([cur, list]) => {
    const byId = new Map(list.map(f => [f.id, f]));
    const ids: string[] = [];
    for (let p = cur ? byId.get(cur)?.parent : null; p; p = byId.get(p)?.parent ?? null) ids.push("f:" + p);
    if (ids.length) openAll(ids);
  });
  function Branch(p: { parent: string | null; depth: number }) {
    return (
      <ul class={p.parent ? "tree-children" : "tree"}>
        <For each={children(p.parent)}>{f => {
          const hasChildren = () => children(f.id).length > 0;
          const open = () => isOpen("f:" + f.id, false);
          return (
            <li>
              <div class="tree-row">
                <a class="tree-item" href={`${BASE}/files?folder=${f.id}`} aria-current={currentFolder() === f.id ? "page" : undefined} title={f.name}>
                  <Show when={p.depth === 0}><span class="tree-tile" aria-hidden="true"><Icon name="folder" /></span></Show>
                  <span class="label">{f.name}</span>
                </a>
                <Show when={hasChildren()}>
                  <button type="button" class="tree-toggle" aria-expanded={open() ? "true" : "false"}
                    aria-label={open() ? t("Collapse {name}", { name: f.name }) : t("Expand {name}", { name: f.name })}
                    onClick={() => setOpen("f:" + f.id, !open())}><Icon name="expand_more" class="tree-chevron" /></button>
                </Show>
              </div>
              <Show when={hasChildren()}>
                <div class="tree-collapse" data-open={open() ? "true" : "false"} inert={!open() || undefined}>
                  <Branch parent={f.id} depth={p.depth + 1} />
                </div>
              </Show>
            </li>
          );
        }}</For>
      </ul>
    );
  }
  async function create() {
    if (!name().trim()) return;
    try {
      await request("/folders", { method: "POST", body: { name: name().trim(), parent: currentFolder() ?? null } });
      setName(""); setCreating(false);
      await loadFolders();
    } catch (e) { setError(errorText(e)); }
  }
  return (
    <div class="grid">
      <ul class="tree">
        <li><a class="tree-item" href={`${BASE}/files`} aria-current={!currentFolder() ? "page" : undefined}>
          <span class="tree-tile" aria-hidden="true"><Icon name="folder_special" /></span><span class="label">{t("All files")}</span></a></li>
      </ul>
      <Branch parent={null} depth={0} />
      <Show when={canWrite("tsuzuri_folders", "create")}>
        <div class="px-2">
          <button type="button" class="btn btn-outline btn-block" onClick={() => setCreating(true)}><Icon name="create_new_folder" />{t("Create folder")}</button>
        </div>
        <Drawer open={creating()} onOpenChange={setCreating} title={t("Create folder")} crumb={t("File library")} onConfirm={() => void create()} width="min(480px, 100vw)">
          <div class="grid gap-4">
            <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
            <TextField label={t("Name")} required value={name()} onInput={setName} autofocus
              hint={currentFolder() ? t("Created inside the open folder.") : t("Created at the top level.")} />
          </div>
        </Drawer>
      </Show>
    </div>
  );
}

type Upload = { name: string; progress: number; error?: string };

export function FileLibrary() {
  const [files, setFiles] = createSignal<FileRow[] | undefined>();
  const [error, setError] = createSignal<string | undefined>();
  const [search, setSearch] = createSignal("");
  const [uploads, setUploads] = createSignal<Upload[]>([]);
  const [open, setOpen] = createSignal<FileRow | undefined>();
  const [dragging, setDragging] = createSignal(false);
  const folder = createMemo(() => currentFolder());

  async function load() {
    try {
      const filter = folder() ? { folder: { _eq: folder() } } : undefined;
      setFiles(await get<FileRow[]>("/files", { fields: fileFields, sort: "-uploaded_on", limit: 200, search: search() || undefined,
        filter: filter ? JSON.stringify(filter) : undefined }));
      setError(undefined);
    } catch (e) { setError(errorText(e)); }
  }
  createEffect(() => folder(), () => { void load(); });

  async function upload(list: FileList | File[]) {
    for (const file of Array.from(list)) {
      const entry: Upload = { name: file.name, progress: 0 };
      setUploads(u => [...u, entry]);
      const update = (patch: Partial<Upload>) => setUploads(u => u.map(x => (x === entry ? Object.assign(entry, patch) && { ...entry } : x)));
      try {
        await uploadFile(file, { folder: folder() ?? "" }, p => update({ progress: p }));
        setUploads(u => u.filter(x => x.name !== file.name || x.error));
      } catch (e) {
        update({ error: errorText(e) });
      }
    }
    void load();
  }

  let timer: number | undefined;
  return (
    <div class="grid gap-4" onDragOver={e => { e.preventDefault(); setDragging(true); }} onDragLeave={() => setDragging(false)}
      onDrop={e => { e.preventDefault(); setDragging(false); if (e.dataTransfer?.files.length) void upload(e.dataTransfer.files); }}>
      <div class="flex flex-wrap gap-2 items-end">
        <label class="sr-only" for="file-search">{t("Search files")}</label>
        <input id="file-search" type="search" class="input input-compact w-64" placeholder={t("Search…")}
          onInput={e => { setSearch(e.currentTarget.value); window.clearTimeout(timer); timer = window.setTimeout(load, 300); }} />
        <span class="flex-1" />
        <Show when={canWrite("tsuzuri_files", "create")}>
          <label class="btn btn-primary cursor-pointer">
            <Icon name="upload" />{t("Upload files")}
            <input type="file" multiple class="sr-only" onChange={e => { if (e.currentTarget.files?.length) void upload(e.currentTarget.files); e.currentTarget.value = ""; }} />
          </label>
        </Show>
      </div>
      <Show when={dragging()}><Notice>{t("Drop files to upload them here.")}</Notice></Show>
      <Show when={uploads().length}>
        <ul class="list-none m-0 p-0 grid gap-2" aria-label={t("Uploads")}>
          <For each={uploads()}>{u => (
            <li class="card p-3 grid gap-1">
              <span class="font-semibold">{u.name}</span>
              <Show when={u.error} fallback={<progress class="w-full" max="1" value={u.progress} aria-label={t("Uploading {name}", { name: u.name })} />}>
                <span class="field-error" role="alert"><Icon name="error" size={18} />{u.error}</span>
              </Show>
            </li>
          )}</For>
        </ul>
      </Show>
      <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
      <Show when={files()} fallback={<div class="skeleton h-64" aria-busy="true" role="status"><span class="sr-only">{t("Loading…")}</span></div>}>
        <Show when={files()!.length} fallback={<EmptyState icon="folder_open" title={t("No files here")}>{t("Upload files or drop them on this page.")}</EmptyState>}>
          <ul class="list-none m-0 p-0 grid gap-4 grid-cols-[repeat(auto-fill,minmax(160px,1fr))]" aria-label={t("Files")}>
            <For each={files()}>{f => (
              <li class="card overflow-hidden">
                <button type="button" class="grid w-full text-start bg-transparent border-0 p-0 cursor-pointer text-fg-accent" onClick={() => setOpen(f)}>
                  <Show when={isImage(f.type)} fallback={<div class="aspect-square grid place-items-center bg-bg-normal text-fg-subdued"><Icon name={fileIcon(f.type)} size={48} /></div>}>
                    <img class="aspect-square w-full object-cover bg-bg-normal" src={thumbURL(f.id)} alt="" loading="lazy" />
                  </Show>
                  <span class="p-3 grid gap-1">
                    <strong class="truncate">{f.title || f.filename_download}</strong>
                    <span class="text-xs text-fg truncate">{f.type ?? "--"} · {formatSize(f.filesize, lang())}</span>
                  </span>
                </button>
              </li>
            )}</For>
          </ul>
        </Show>
      </Show>
      <Show when={open()} keyed>{f => <FileDrawer file={f} onClose={() => setOpen(undefined)} onChanged={() => { setOpen(undefined); void load(); }} />}</Show>
    </div>
  );
}

export function FileDrawer(props: { file: FileRow; onClose: () => void; onChanged: () => void }) {
  const f = props.file;
  const [title, setTitle] = createSignal(f.title ?? "");
  const [description, setDescription] = createSignal(f.description ?? "");
  const [folder, setFolder] = createSignal(f.folder ?? "");
  const [fx, setFx] = createSignal(f.focal_point_x === null || f.focal_point_x === undefined ? "" : String(f.focal_point_x));
  const [fy, setFy] = createSignal(f.focal_point_y === null || f.focal_point_y === undefined ? "" : String(f.focal_point_y));
  const [error, setError] = createSignal<string | undefined>();
  const [confirm, setConfirm] = createSignal(false);
  const [progress, setProgress] = createSignal<number | undefined>();
  const writable = canWrite("tsuzuri_files", "update");
  async function save() {
    try {
      await request(`/files/${f.id}`, { method: "PATCH", body: { title: title() || null, description: description() || null, folder: folder() || null,
        focal_point_x: fx() === "" ? null : Number(fx()), focal_point_y: fy() === "" ? null : Number(fy()) } });
      props.onChanged();
    } catch (e) { setError(errorText(e)); }
  }
  async function replace(file: File) {
    try {
      await uploadFile(file, {}, setProgress, f.id);
      props.onChanged();
    } catch (e) { setError(errorText(e)); setProgress(undefined); }
  }
  return (
    <Drawer open onOpenChange={o => { if (!o) props.onClose(); }} title={f.title || f.filename_download} crumb={t("File library")}
      onConfirm={writable ? () => void save() : undefined}>
      <div class="grid gap-6 max-w-[792px]">
        <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
        <Show when={isImage(f.type)} fallback={<div class="h-48 grid place-items-center bg-bg-normal rounded-[var(--theme--border-radius)]"><Icon name={fileIcon(f.type)} size={64} /></div>}>
          <img class="max-h-80 w-auto mx-auto rounded-[var(--theme--border-radius)] bg-bg-normal" src={assetURL(f.id, { width: 800, fit: "inside", format: "auto" })}
            alt={t("Preview of {name}", { name: f.title || f.filename_download })} />
        </Show>
        <dl class="grid grid-cols-[auto_1fr] gap-x-6 gap-y-2 m-0">
          <dt class="font-semibold">{t("Type")}</dt><dd class="m-0">{f.type ?? "--"}</dd>
          <dt class="font-semibold">{t("Size")}</dt><dd class="m-0">{formatSize(f.filesize, lang())}</dd>
          <Show when={f.width}><dt class="font-semibold">{t("Dimensions")}</dt><dd class="m-0">{f.width} × {f.height}</dd></Show>
          <dt class="font-semibold">{t("File name")}</dt><dd class="m-0 break-all">{f.filename_download}</dd>
        </dl>
        <div class="flex flex-wrap gap-2">
          <a class="btn btn-secondary" href={assetURL(f.id, { download: "true" })} download><Icon name="download" />{t("Download")}</a>
          <Show when={writable}>
            <label class="btn btn-secondary cursor-pointer"><Icon name="swap_horiz" />{t("Replace file")}
              <input type="file" class="sr-only" onChange={e => { const x = e.currentTarget.files?.[0]; if (x) void replace(x); }} /></label>
          </Show>
          <Show when={canWrite("tsuzuri_files", "delete")}>
            <button type="button" class="btn btn-danger" onClick={() => setConfirm(true)}><Icon name="delete" />{t("Delete")}</button>
          </Show>
        </div>
        <Show when={progress() !== undefined}><progress class="w-full" max="1" value={progress()} aria-label={t("Uploading the replacement")} /></Show>
        <div class="grid gap-x-8 gap-y-6 md:grid-cols-2">
          <TextField class="md:col-span-2" label={t("Title")} value={title()} onInput={setTitle} readonly={!writable} />
          <TextField class="md:col-span-2" multiline label={t("Description")} value={description()} onInput={setDescription} readonly={!writable} />
          <SelectField label={t("Folder")} value={folder()} onChange={setFolder} disabled={!writable}
            options={[{ value: "", text: t("No folder") }, ...folders().map(x => ({ value: x.id, text: x.name }))]} />
          <Show when={isImage(f.type)}>
            <div class="grid grid-cols-2 gap-4">
              <TextField label={t("Focal point X")} type="number" value={fx()} onInput={setFx} readonly={!writable} hint={t("In pixels from the left.")} />
              <TextField label={t("Focal point Y")} type="number" value={fy()} onInput={setFy} readonly={!writable} hint={t("In pixels from the top.")} />
            </div>
          </Show>
        </div>
      </div>
      <Confirm open={confirm()} onOpenChange={setConfirm} title={t("Delete {name}?", { name: f.title || f.filename_download })}
        body={t("Items that use this file lose it. This can't be undone.")} action={t("Delete")}
        onConfirm={() => { setConfirm(false); void request(`/files/${f.id}`, { method: "DELETE" }).then(props.onChanged, e => setError(errorText(e))); }} />
    </Drawer>
  );
}
