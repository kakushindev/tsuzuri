// Files and assets for the studio (PRD AST): uploads with progress, and
// asset URLs (served same-origin, so the session cookie authorizes them).
import { API, ApiError, type Envelope } from "./api.ts";

export type FileRow = {
  id: string; title: string | null; type: string | null; filesize: string | number | null; width: number | null; height: number | null;
  folder: string | null; filename_download: string; description?: string | null; tags?: string[] | null; uploaded_on?: string | null;
  focal_point_x?: number | null; focal_point_y?: number | null;
};
export type Folder = { id: string; name: string; parent: string | null };

export const fileFields = "id,title,type,filesize,width,height,folder,filename_download,description,tags,uploaded_on,focal_point_x,focal_point_y";

export function assetURL(id: string, params: Record<string, string | number> = {}): string {
  const q = new URLSearchParams(Object.entries(params).map(([k, v]) => [k, String(v)]));
  const s = q.toString();
  return `/assets/${encodeURIComponent(id)}${s ? "?" + s : ""}`;
}

export function thumbURL(id: string, size = 300): string {
  return assetURL(id, { width: size, height: size, fit: "cover", format: "auto" });
}

export function isImage(type: string | null | undefined): boolean {
  return !!type && /^image\/(jpeg|png|webp|gif|tiff|avif|heif)$/.test(type);
}

/** Uploads (POST) or replaces (PATCH with id) through XHR, reporting progress 0..1. */
export function uploadFile(file: File, fields: Record<string, string>, onProgress?: (p: number) => void, replace?: string): Promise<FileRow> {
  return new Promise((resolve, reject) => {
    const form = new FormData();
    for (const [k, v] of Object.entries(fields)) if (v) form.append(k, v);
    form.append("file", file, file.name);
    const xhr = new XMLHttpRequest();
    xhr.open(replace ? "PATCH" : "POST", `${API}/files${replace ? "/" + encodeURIComponent(replace) : ""}?fields=${fileFields}`);
    xhr.withCredentials = true;
    xhr.upload.onprogress = e => { if (e.lengthComputable) onProgress?.(e.loaded / e.total); };
    xhr.onerror = () => reject(new ApiError(0, "network", "Couldn't reach the server. Check your connection, then try again."));
    xhr.onload = () => {
      let body: Envelope<FileRow> | undefined;
      try { body = JSON.parse(xhr.responseText); } catch { /* not JSON */ }
      if (xhr.status >= 200 && xhr.status < 300 && body?.data) resolve(body.data);
      else reject(new ApiError(xhr.status, body?.error?.code ?? "http_" + xhr.status, body?.error?.message ?? `The server answered ${xhr.status}.`, body?.error?.details));
    };
    xhr.send(form);
  });
}

export function formatSize(n: string | number | null | undefined, locale = "en-US"): string {
  const v = Number(n ?? 0);
  if (!v) return "—";
  const units = ["B", "kB", "MB", "GB", "TB"];
  const i = Math.min(units.length - 1, Math.floor(Math.log(v) / Math.log(1000)));
  return `${(v / 1000 ** i).toLocaleString(locale, { maximumFractionDigits: 1 })} ${units[i]}`;
}

export function fileIcon(type: string | null | undefined): string {
  if (!type) return "draft";
  if (type.startsWith("image/")) return "image";
  if (type.startsWith("video/")) return "movie";
  if (type.startsWith("audio/")) return "audio_file";
  if (type === "application/pdf") return "picture_as_pdf";
  if (type.includes("zip") || type.includes("compressed")) return "folder_zip";
  if (type.startsWith("text/")) return "description";
  return "draft";
}

/**
 * The pixel size to ask the server for: the box in CSS pixels times the screen's
 * density (at most 2×), in steps of 160 so neighbours share cached copies, and never
 * larger than the original.
 */
export function requestSize(box: number, file: { width?: number | null; height?: number | null }, dpr = typeof devicePixelRatio === "number" ? devicePixelRatio : 1): number {
  const want = Math.ceil((box * Math.min(Math.max(dpr, 1), 2)) / 160) * 160;
  const largest = Math.max(file.width ?? 0, file.height ?? 0);
  return largest > 0 ? Math.min(want, largest) : want;
}

