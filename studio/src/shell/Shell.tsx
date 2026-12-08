import { Dialog } from "@kobalte/core/dialog";
import { HeaderSlot } from "../components/HeaderActions.tsx";
import { Logo } from "../components/Logo.tsx";
import { DropdownMenu } from "@kobalte/core/dropdown-menu";
import { Tooltip } from "@kobalte/core/tooltip";
import type { JSX } from "@solidjs/web";
import { createEffect, createSignal, For, onSettled, Show } from "solid-js";
import { Icon } from "../components/Icon.tsx";
import { aiStatus, loadAIStatus, setAssistantOpen } from "../lib/ai.ts";
import { NAV_MAX, NAV_MIN, navScroll, navWidth, saveNavScroll, saveNavWidth, setNavWidth } from "../lib/navstate.ts";
import { get, request } from "../lib/api.ts";
import { EmptyState } from "../components/Notice.tsx";
import { lang, t } from "../lib/i18n.ts";
import { BASE, location, navigate } from "../lib/router.ts";
import { displayName, project, signOut, state } from "../lib/session.ts";

type Module = { id: string; icon: string; label: () => string; href: string; admin?: boolean };

const modules: Module[] = [
  { id: "content", icon: "stacks", label: () => t("Content"), href: BASE + "/content" },
  { id: "users", icon: "group", label: () => t("Users"), href: BASE + "/users" },
  { id: "files", icon: "folder", label: () => t("Files"), href: BASE + "/files" },
  { id: "settings", icon: "settings", label: () => t("Settings"), href: BASE + "/settings", admin: true },
];

function activeModule(): string {
  const p = location().split("?")[0];
  return modules.find(m => p === m.href || p.startsWith(m.href + "/"))?.id ?? (p.startsWith(BASE + "/account") ? "account" : "content");
}

function RailButton(props: { label: string; href?: string; current?: boolean; onClick?: () => void; children: JSX.Element }) {
  return (
    <Tooltip placement="right" openDelay={300}>
      <Show when={props.href} fallback={
        <Tooltip.Trigger as="button" type="button" class="rail-button" aria-label={props.label} onClick={props.onClick}>{props.children}</Tooltip.Trigger>
      }>
        {href => <Tooltip.Trigger as="a" class="rail-button" href={href()} aria-label={props.label}
          aria-current={props.current ? "page" : undefined}>{props.children}</Tooltip.Trigger>}
      </Show>
      <Tooltip.Portal>
        <Tooltip.Content class="popover" style={{ "min-width": "0", padding: "6px 10px", "font-size": "12px" }}>{props.label}</Tooltip.Content>
      </Tooltip.Portal>
    </Tooltip>
  );
}

function initials(): string {
  const s = state();
  if (s.kind !== "ready") return "?";
  const n = displayName(s.me).trim();
  return n.split(/\s+/).slice(0, 2).map(w => w[0]?.toUpperCase() ?? "").join("") || "?";
}

function ModuleRail(props: { onNotifications: () => void; onAssistant: () => void }) {
  const isAdmin = () => { const s = state(); return s.kind === "ready" && s.access.admin; };
  return (
    <nav class="rail" aria-label={t("Content") + " / " + t("Settings")}>
      <a class="rail-logo" href={BASE + "/content"} aria-label={project()?.project_name ?? "Tsuzuri"}>
        <Logo size={28} />
      </a>
      <For each={modules.filter(m => !m.admin || isAdmin())}>
        {m => (
          <RailButton label={m.label()} href={m.href} current={activeModule() === m.id}>
            <Icon name={m.icon} filled={activeModule() === m.id} />
          </RailButton>
        )}
      </For>
      <div class="rail-spacer" />
      <Show when={aiStatus()?.assistant.enabled}>
        <RailButton label={t("Assistant")} onClick={props.onAssistant}><Icon name="smart_toy" /></RailButton>
      </Show>
      <RailButton label={unread() ? t("Notifications, {n} unread", { n: unread() }) : t("Notifications")} onClick={props.onNotifications}>
        <Icon name="notifications" />
        <Show when={unread()}><span class="badge" aria-hidden="true">{unread()}</span></Show>
      </RailButton>
      <DropdownMenu placement="right-end">
        <DropdownMenu.Trigger class="rail-button" aria-label={t("Your account")}>
          <span class="avatar" aria-hidden="true">{initials()}</span>
        </DropdownMenu.Trigger>
        <DropdownMenu.Portal>
          <DropdownMenu.Content class="popover">
            <DropdownMenu.Item class="menu-item" onSelect={() => navigate(BASE + "/account")}>
              <Icon name="account_circle" />{t("Your account")}
            </DropdownMenu.Item>
            <DropdownMenu.Item class="menu-item" onSelect={() => void signOut()}>
              <Icon name="logout" />{t("Sign out")}
            </DropdownMenu.Item>
          </DropdownMenu.Content>
        </DropdownMenu.Portal>
      </DropdownMenu>
    </nav>
  );
}

type Note = { id: number; subject: string; message: string | null; collection: string | null; item: string | null; timestamp: string; status: string };

const [notes, setNotes] = createSignal<Note[]>([]);
const unread = () => notes().filter(n => n.status === "inbox").length;
async function loadNotes() {
  try { setNotes(await get<Note[]>("/notifications", { fields: "id,subject,message,collection,item,timestamp,status", sort: "-id", limit: 50 })); } catch { /* no access */ }
}
let polling: number | undefined;
function pollNotes() {
  if (polling !== undefined) return;
  void loadNotes();
  polling = window.setInterval(() => { if (document.visibilityState === "visible") void loadNotes(); }, 60_000);
}

function NotificationsDrawer(props: { open: boolean; onOpenChange: (open: boolean) => void }) {
  const [archived, setArchived] = createSignal(false);
  createEffect(() => props.open, open => { if (open) void loadNotes(); });
  const shown = () => notes().filter(n => (n.status === "archived") === archived());
  const setStatus = (n: Note, status: string) => void request(`/notifications/${n.id}`, { method: "PATCH", body: { status } }).then(loadNotes, () => undefined);
  return (
    <Dialog open={props.open} onOpenChange={props.onOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay class="scrim" />
        <Dialog.Content class="drawer" style={{ width: "min(420px, 100vw)" }}>
          <div class="header">
            <div class="header-titles"><Dialog.Title class="header-title">{t("Notifications")}</Dialog.Title></div>
            <Dialog.CloseButton class="btn-icon" aria-label={t("Close")}><Icon name="close" /></Dialog.CloseButton>
          </div>
          <div class="segmented mx-4 mt-4" role="group" aria-label={t("Show")}>
            <button type="button" aria-pressed={archived() ? "false" : "true"} onClick={() => setArchived(false)}>{t("Inbox")}</button>
            <button type="button" aria-pressed={archived() ? "true" : "false"} onClick={() => setArchived(true)}>{t("Archive")}</button>
          </div>
          <Show when={shown().length} fallback={<EmptyState icon="notifications" title={t("No notifications")}>{t("Mentions, assignments and finished exports appear here.")}</EmptyState>}>
            <ul class="list-none m-0 p-4 grid gap-3 overflow-auto" aria-label={t("Notifications")}>
              <For each={shown()}>{n => (
                <li class="card p-3 grid gap-1">
                  <strong class="text-fg-accent">{n.subject}</strong>
                  <span class="text-xs">{new Date(n.timestamp).toLocaleString(lang())}</span>
                  <span class="flex gap-2 flex-wrap">
                    <Show when={n.collection && n.item}>
                      <a class="btn btn-secondary" href={`${BASE}/content/${encodeURIComponent(n.collection!)}/${encodeURIComponent(n.item!)}`}
                        onClick={() => { setStatus(n, "archived"); props.onOpenChange(false); }}>{t("Open item")}</a>
                    </Show>
                    <button type="button" class="btn btn-secondary" onClick={() => setStatus(n, n.status === "inbox" ? "archived" : "inbox")}>
                      {n.status === "inbox" ? t("Archive") : t("Move to inbox")}</button>
                  </span>
                </li>
              )}</For>
            </ul>
          </Show>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog>
  );
}

export type SidebarSection = { id: string; icon: string; title: string; body: JSX.Element; open?: boolean };

export function Shell(props: {
  crumb?: string;
  title: string;
  /** One line under the header saying what the page is for. */
  description?: string;
  back?: string;
  /** The navigation pane's content; pages without one get no pane. */
  nav?: JSX.Element;
  navLabel: string;
  actions?: JSX.Element;
  sidebar?: SidebarSection[];
  children: JSX.Element;
}) {
  const [navMode, setNavMode] = createSignal<"open" | "collapsed" | "overlay">("open");
  const [sidebarMode, setSidebarMode] = createSignal<"default" | "collapsed" | "open">("default");
  const [notifications, setNotifications] = createSignal(false);
  onSettled(pollNotes);
  onSettled(() => { if (!aiStatus()) void loadAIStatus(); });
  const [scrolled, setScrolled] = createSignal(false);
  const [resizing, setResizing] = createSignal(false);
  let main!: HTMLElement, navBody: HTMLDivElement | undefined;
  // The shell remounts with each page; put the navigation back where it was.
  onSettled(() => { if (navBody) navBody.scrollTop = navScroll(props.navLabel); });
  const hasNav = () => props.nav !== undefined;

  const narrow = () => window.matchMedia("(max-width: 959px)").matches;
  const medium = () => window.matchMedia("(max-width: 1259px)").matches;

  const toggleNav = () => setNavMode(m => narrow() ? (m === "overlay" ? "open" : "overlay") : (m === "collapsed" ? "open" : "collapsed"));
  // Shown as a column from 1260 px up unless closed; opens over the page below that.
  const [wide, setWide] = createSignal(!medium());
  onSettled(() => {
    const mq = window.matchMedia("(max-width: 1259px)");
    const on = () => { setWide(!mq.matches); if (sidebarMode() === "open") setSidebarMode("default"); };
    mq.addEventListener("change", on);
    return () => mq.removeEventListener("change", on);
  });
  const sidebarShown = () => wide() ? sidebarMode() === "default" : sidebarMode() === "open";
  const toggleSidebar = () => setSidebarMode(m => medium() ? (m === "open" ? "default" : "open") : (m === "collapsed" ? "default" : "collapsed"));

  onSettled(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      if (navMode() === "overlay") setNavMode("open");
      if (sidebarMode() === "open") setSidebarMode("default");
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  });
  const closeOverlays = () => {
    if (navMode() === "overlay") setNavMode("open");
    if (sidebarMode() === "open") setSidebarMode("default");
  };

  // Navigating closes the navigation overlay.
  createEffect(() => location(), () => { if (navMode() === "overlay") setNavMode("open"); });

  return (
    <div class="shell" data-nav={hasNav() ? navMode() : "none"} data-sidebar={(props.sidebar ?? []).length ? sidebarMode() : "none"} data-resizing={resizing() ? "true" : undefined}
      style={navMode() === "collapsed" || !hasNav() ? undefined : { "--nav-width": `${navWidth()}px` }}>
      <a class="skip-link" href="#main">{t("Skip to content")}</a>
      <Show when={hasNav()}><a class="skip-link" href="#navigation">{t("Skip to navigation")}</a></Show>
      <ModuleRail onNotifications={() => setNotifications(true)} onAssistant={() => setAssistantOpen(true)} />
      <Show when={hasNav()}>
      <nav class="nav" id="navigation" aria-label={props.navLabel} tabindex="-1">
        <div class="nav-project">
          <div style={{ flex: "1", "min-width": "0" }}>
            <strong>{project()?.project_name}</strong>
            <Show when={project()?.project_descriptor}>{d => <small>{d()}</small>}</Show>
          </div>
        </div>
        <div class="nav-body" ref={navBody} onScroll={() => saveNavScroll(props.navLabel, navBody!.scrollTop)}>{props.nav}</div>
        <div class="nav-resizer" role="separator" aria-orientation="vertical" aria-label={t("Resize navigation")} tabindex="0"
          aria-valuemin={NAV_MIN} aria-valuemax={NAV_MAX} aria-valuenow={navWidth()}
          onPointerDown={e => { e.preventDefault(); e.currentTarget.setPointerCapture(e.pointerId); setResizing(true); }}
          onPointerMove={e => { if (resizing()) setNavWidth(e.clientX - (e.currentTarget.parentElement!.getBoundingClientRect().left)); }}
          onPointerUp={() => { setResizing(false); saveNavWidth(); }}
          onDblClick={() => { setNavWidth(260); saveNavWidth(); }}
          onKeyDown={e => {
            const step = e.shiftKey ? 48 : 16;
            if (e.key === "ArrowLeft") { setNavWidth(navWidth() - step); saveNavWidth(); e.preventDefault(); }
            if (e.key === "ArrowRight") { setNavWidth(navWidth() + step); saveNavWidth(); e.preventDefault(); }
          }} />
      </nav>
      </Show>
      <main class="main" id="main" tabindex="-1" data-scrolled={scrolled() ? "true" : "false"} ref={main}
        onScroll={() => setScrolled(main.scrollTop > 0)}>
        <header class="header">
          <Show when={hasNav()}>
          <button type="button" class="btn-icon nav-toggle-mobile" aria-label={t("Open navigation")} aria-expanded={(navMode() === "overlay") ? "true" : "false"}
            aria-controls="navigation" onClick={toggleNav}><Icon name="menu" /></button>
          <button type="button" class="btn-icon hidden min-[960px]:inline-flex" aria-label={navMode() === "collapsed" ? t("Expand navigation") : t("Collapse navigation")}
            aria-expanded={(navMode() !== "collapsed") ? "true" : "false"} aria-controls="navigation" onClick={toggleNav}>
            <Icon name={navMode() === "collapsed" ? "left_panel_open" : "left_panel_close"} />
          </button>
          </Show>
          <Show when={props.back}>{href => <a class="btn-icon" href={href()} aria-label={t("Go back")}><Icon name="arrow_back" /></a>}</Show>
          <div class="header-titles">
            <Show when={props.crumb}>{c => <div class="header-crumb">{c()}</div>}</Show>
            <h1 class="header-title" title={props.title}>{props.title}</h1>
          </div>
          <div class="header-actions"><HeaderSlot />{props.actions}</div>
          <Show when={(props.sidebar ?? []).length}>
            <button type="button" class="btn-icon sidebar-open" aria-label={sidebarShown() ? t("Hide details") : t("Show details")}
              aria-expanded={sidebarShown() ? "true" : "false"} aria-controls="details" onClick={toggleSidebar}>
              <Icon name={sidebarShown() ? "right_panel_close" : "right_panel_open"} />
            </button>
          </Show>
        </header>
        <div class="page">
          <Show when={props.description}>{d => <p class="page-intro">{d()}</p>}</Show>
          {props.children}
        </div>
      </main>
      <Show when={(props.sidebar ?? []).length}>
      <aside class="sidebar" id="details" aria-label={t("Details")}>
        <div class="sidebar-head">
          <span>{t("Details")}</span>
          <button type="button" class="btn-icon" aria-label={t("Hide details")} onClick={toggleSidebar}><Icon name="close" /></button>
        </div>
        <For each={props.sidebar ?? []}>
          {s => (
            <details class="sidebar-section" open={s.open}>
              <summary aria-label={s.title}><Icon name={s.icon} /><span class="label">{s.title}</span></summary>
              <div class="body">{s.body}</div>
            </details>
          )}
        </For>
      </aside>
      </Show>
      {/* Dims the page under the navigation or details panel when they open over it. */}
      <div class="shell-scrim" aria-hidden="true" onClick={closeOverlays} />
      <NotificationsDrawer open={notifications()} onOpenChange={setNotifications} />
    </div>
  );
}
