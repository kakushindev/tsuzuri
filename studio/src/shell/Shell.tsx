import { Dialog } from "@kobalte/core/dialog";
import { DropdownMenu } from "@kobalte/core/dropdown-menu";
import { Tooltip } from "@kobalte/core/tooltip";
import type { JSX } from "@solidjs/web";
import { createEffect, createSignal, For, onCleanup, onSettled, Show } from "solid-js";
import { Icon } from "../components/Icon.tsx";
import { EmptyState } from "../components/Notice.tsx";
import { t } from "../lib/i18n.ts";
import { BASE, location, navigate } from "../lib/router.ts";
import { displayName, project, signOut, state } from "../lib/session.ts";

type Module = { id: string; icon: string; label: () => string; href: string; admin?: boolean };

const modules: Module[] = [
  { id: "content", icon: "box", label: () => t("Content"), href: BASE + "/content" },
  { id: "users", icon: "people_alt", label: () => t("User directory"), href: BASE + "/users" },
  { id: "files", icon: "folder", label: () => t("File library"), href: BASE + "/files" },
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

function ModuleRail(props: { onNotifications: () => void }) {
  const isAdmin = () => { const s = state(); return s.kind === "ready" && s.access.admin; };
  return (
    <nav class="rail" aria-label={t("Content") + " / " + t("Settings")}>
      <a class="rail-logo" href={BASE + "/content"} aria-label={project()?.project_name ?? "Tsuzuri"}>
        <span aria-hidden="true">{(project()?.project_name ?? "T").slice(0, 1).toUpperCase()}</span>
      </a>
      <For each={modules.filter(m => !m.admin || isAdmin())}>
        {m => (
          <RailButton label={m.label()} href={m.href} current={activeModule() === m.id}>
            <Icon name={m.icon} filled={activeModule() === m.id} />
          </RailButton>
        )}
      </For>
      <div class="rail-spacer" />
      <RailButton label={t("Notifications")} onClick={props.onNotifications}>
        <Icon name="notifications" />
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

function NotificationsDrawer(props: { open: boolean; onOpenChange: (open: boolean) => void }) {
  return (
    <Dialog open={props.open} onOpenChange={props.onOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay class="scrim" />
        <Dialog.Content class="drawer" style={{ width: "min(420px, 100vw)" }}>
          <div class="header">
            <div class="header-titles"><Dialog.Title class="header-title">{t("Notifications")}</Dialog.Title></div>
            <Dialog.CloseButton class="btn-icon" aria-label={t("Close")}><Icon name="close" /></Dialog.CloseButton>
          </div>
          <EmptyState icon="notifications" title={t("No notifications")}>{t("Mentions, assignments and finished exports appear here.")}</EmptyState>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog>
  );
}

export type SidebarSection = { id: string; icon: string; title: string; body: JSX.Element; open?: boolean };

export function Shell(props: {
  crumb?: string;
  title: string;
  back?: string;
  nav: JSX.Element;
  navLabel: string;
  actions?: JSX.Element;
  sidebar?: SidebarSection[];
  children: JSX.Element;
}) {
  const [navMode, setNavMode] = createSignal<"open" | "collapsed" | "overlay">("open");
  const [sidebarMode, setSidebarMode] = createSignal<"default" | "collapsed" | "open">("default");
  const [notifications, setNotifications] = createSignal(false);
  const [scrolled, setScrolled] = createSignal(false);
  let main!: HTMLElement;

  const narrow = () => window.matchMedia("(max-width: 959px)").matches;
  const medium = () => window.matchMedia("(max-width: 1259px)").matches;

  const toggleNav = () => setNavMode(m => narrow() ? (m === "overlay" ? "open" : "overlay") : (m === "collapsed" ? "open" : "collapsed"));
  const toggleSidebar = () => setSidebarMode(m => medium() ? (m === "open" ? "default" : "open") : (m === "collapsed" ? "default" : "collapsed"));

  onSettled(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      if (navMode() === "overlay") setNavMode("open");
      if (sidebarMode() === "open") setSidebarMode("default");
    };
    window.addEventListener("keydown", onKey);
    onCleanup(() => window.removeEventListener("keydown", onKey));
  });

  // Navigating closes the navigation overlay.
  createEffect(() => location(), () => { if (navMode() === "overlay") setNavMode("open"); });

  return (
    <div class="shell" data-nav={navMode()} data-sidebar={sidebarMode()}>
      <a class="skip-link" href="#main">{t("Skip to content")}</a>
      <a class="skip-link" href="#navigation">{t("Skip to navigation")}</a>
      <ModuleRail onNotifications={() => setNotifications(true)} />
      <nav class="nav" id="navigation" aria-label={props.navLabel} tabindex="-1">
        <div class="nav-project">
          <div style={{ flex: "1", "min-width": "0" }}>
            <strong>{project()?.project_name}</strong>
            <Show when={project()?.project_descriptor}>{d => <small>{d()}</small>}</Show>
          </div>
        </div>
        {props.nav}
      </nav>
      <main class="main" id="main" tabindex="-1" data-scrolled={scrolled() ? "true" : "false"} ref={main}
        onScroll={() => setScrolled(main.scrollTop > 0)}>
        <header class="header">
          <button type="button" class="btn-icon nav-toggle-mobile" aria-label={t("Open navigation")} aria-expanded={(navMode() === "overlay") ? "true" : "false"}
            aria-controls="navigation" onClick={toggleNav}><Icon name="menu" /></button>
          <button type="button" class="btn-icon hidden min-[960px]:inline-flex" aria-label={navMode() === "collapsed" ? t("Expand navigation") : t("Collapse navigation")}
            aria-expanded={(navMode() !== "collapsed") ? "true" : "false"} aria-controls="navigation" onClick={toggleNav}>
            <Icon name={navMode() === "collapsed" ? "left_panel_open" : "left_panel_close"} />
          </button>
          <Show when={props.back}>{href => <a class="btn btn-secondary btn-round" href={href()} aria-label={t("Go back")}><Icon name="arrow_back" /></a>}</Show>
          <div class="header-titles">
            <Show when={props.crumb}>{c => <div class="header-crumb">{c()}</div>}</Show>
            <h1 class="header-title" title={props.title}>{props.title}</h1>
          </div>
          <div class="header-actions">{props.actions}</div>
        </header>
        <div class="page">{props.children}</div>
      </main>
      <aside class="sidebar" aria-label={t("Context sidebar")}>
        <button type="button" class="sidebar-toggle" aria-label={t("Toggle sidebar")} aria-expanded={(sidebarMode() !== "collapsed") ? "true" : "false"} onClick={toggleSidebar}>
          <Icon name={sidebarMode() === "collapsed" ? "right_panel_open" : "right_panel_close"} />
        </button>
        <For each={props.sidebar ?? []}>
          {s => (
            <details class="sidebar-section" open={s.open}>
              <summary aria-label={s.title}><Icon name={s.icon} /><span class="label">{s.title}</span></summary>
              <div class="body">{s.body}</div>
            </details>
          )}
        </For>
      </aside>
      <NotificationsDrawer open={notifications()} onOpenChange={setNotifications} />
    </div>
  );
}
