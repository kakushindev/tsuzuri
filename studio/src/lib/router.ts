// A small history router for the studio under /admin.
import { createSignal } from "solid-js";

export const BASE = "/admin";

const [location, setLocation] = createSignal(currentPath());
export { location };

let allowLeave: (() => boolean) | undefined;

export function guardNavigation(guard: () => boolean): () => void {
  allowLeave = guard;
  return () => { if (allowLeave === guard) allowLeave = undefined; };
}

function currentPath(): string {
  return typeof window === "undefined" ? BASE : window.location.pathname + window.location.search;
}

if (typeof window !== "undefined") {
  window.addEventListener("popstate", () => {
    if (allowLeave && !allowLeave()) {
      history.pushState(null, "", location());
      return;
    }
    setLocation(currentPath());
  });
}

export function navigate(to: string, opts: { replace?: boolean } = {}) {
  if (to === currentPath() || (allowLeave && !allowLeave())) return;
  if (opts.replace) history.replaceState(null, "", to);
  else history.pushState(null, "", to);
  setLocation(currentPath());
}

/** Intercepts same-origin left clicks on <a href="/admin/..."> links. */
export function interceptLinks(root: HTMLElement) {
  root.addEventListener("click", e => {
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    const a = (e.target as Element).closest?.("a");
    if (!a || a.target || a.hasAttribute("download") || a.origin !== window.location.origin) return;
    if (!a.pathname.startsWith(BASE)) return;
    if (a.getAttribute("href")?.startsWith("#")) return; // in-page links (skip links)
    e.preventDefault();
    navigate(a.pathname + a.search);
  });
}

export type Route =
  | { name: "login"; error?: string; redirect?: string }
  | { name: "shared"; id: string }
  | { name: "forgot-password" }
  | { name: "reset-password"; token: string }
  | { name: "accept-invite"; token: string }
  | { name: "content"; collection?: string; id?: string; creating?: true }
  | { name: "users" }
  | { name: "files" }
  | { name: "settings"; page: string; sub?: string }
  | { name: "account" }
  | { name: "oauth"; query: URLSearchParams }
  | { name: "not-found" };

export function match(path: string): Route {
  const u = new URL(path, "http://x");
  const parts = u.pathname.replace(/\/+$/, "").split("/").filter(Boolean).map(decodeURIComponent);
  if (parts[0] !== "admin" || parts.length === 1) return { name: "content" };
  switch (parts[1]) {
    case "shared":
      return parts[2] ? { name: "shared", id: parts[2] } : { name: "not-found" };
    case "forgot-password":
      return { name: "forgot-password" };
    case "reset-password":
      return { name: "reset-password", token: u.searchParams.get("token") ?? "" };
    case "accept-invite":
      return { name: "accept-invite", token: u.searchParams.get("token") ?? "" };
    case "login":
      return { name: "login", error: u.searchParams.get("error") ?? undefined, redirect: u.searchParams.get("redirect") ?? undefined };
    case "content":
      return parts[2] && !parts[3] && u.searchParams.get("create") === "1"
        ? { name: "content", collection: parts[2], creating: true }
        : { name: "content", collection: parts[2], id: parts[3] };
    case "users":
      return { name: "users" };
    case "files":
      return { name: "files" };
    case "settings":
      return parts[3] ? { name: "settings", page: parts[2], sub: parts[3] } : { name: "settings", page: parts[2] ?? "project" };
    case "account":
      return { name: "account" };
    case "oauth":
      return { name: "oauth", query: u.searchParams };
  }
  return { name: "not-found" };
}

/** Only local studio paths are valid post-login destinations. */
export function safeRedirect(to: string | undefined): string {
  return to && to.startsWith(BASE + "/") && !to.startsWith("//") && !to.startsWith(BASE + "/login") ? to : BASE + "/content";
}
