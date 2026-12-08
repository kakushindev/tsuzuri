import { createEffect, createMemo, Match, onSettled, Show, Switch, untrack } from "solid-js";
import { Icon } from "./components/Icon.tsx";
import { Mark } from "./components/Logo.tsx";
import { Toaster } from "./components/Toast.tsx";
import { EmptyState, Notice } from "./components/Notice.tsx";
import { lang, t } from "./lib/i18n.ts";
import { BASE, location, match, navigate } from "./lib/router.ts";
import { collections, load, signOut, state } from "./lib/session.ts";
import { Account } from "./pages/Account.tsx";
import { Login } from "./pages/Login.tsx";
import { FlowPage, FlowsList } from "./pages/Flows.tsx";
import { MCPSettings } from "./pages/MCP.tsx";
import { Integrations } from "./pages/Integrations.tsx";
import { AISettings } from "./pages/AI.tsx";
import { aiStatus, assistantOpen, setAssistantOpen } from "./lib/ai.ts";
import { AssistantDrawer } from "./shell/Assistant.tsx";
import { OAuthConsent } from "./pages/OAuth.tsx";
import { AppearanceSettings, ProjectSettings, settingsAbout, SettingsNav, settingsTitle } from "./pages/Settings.tsx";
import { CollectionPage, collectionTitle, DataModel } from "./pages/DataModel.tsx";
import { Policies, PolicyPage } from "./pages/Policies.tsx";
import { Translations } from "./pages/Translations.tsx";
import { Users, UsersNav } from "./pages/Users.tsx";
import { ContentPage } from "./pages/Content.tsx";
import { FileLibrary, FilesNav } from "./pages/Files.tsx";
import { ForgotPassword, SetPassword, SharedView } from "./pages/Public.tsx";
import { ActivityLog, SystemLogs } from "./pages/Admin.tsx";
import { ContentNav } from "./shell/ContentNav.tsx";
import { label } from "./shell/treeLogic.ts";
import { Shell } from "./shell/Shell.tsx";

function Studio() {
  const route = createMemo(() => match(location()));
  const isAdmin = () => { const s = state(); return s.kind === "ready" && s.access.admin; };


  return (
    <Switch>
      <Match when={route().name === "content" && !(route() as { collection?: string }).collection}>
        <Shell navLabel={t("Collections")} nav={<ContentNav />} title={t("Content")}>
          <EmptyState icon="box" title={t("Pick a collection")}>
            {collections().length ? t("Choose a collection in the navigation to browse its items.") : t("No collections yet")}
          </EmptyState>
        </Shell>
      </Match>
      <Match when={route().name === "content" && route()} keyed>
        {r => {
          const c = r as { collection: string; id?: string; creating?: true };
          return <ContentPage collection={c.collection} id={c.id} creating={c.creating} />;
        }}
      </Match>
      <Match when={route().name === "settings" && route()}>
        {r => {
          const page = () => (r() as { page: string }).page;
          const sub = () => (r() as { sub?: string }).sub;
          const title = () => page() === "data-model" && sub() ? collectionTitle(sub()!) : page() === "policies" && sub() ? t("Policy") : page() === "flows" && sub() ? t("Automation") : settingsTitle(page());
          const crumb = () => sub() ? `${t("Settings")} / ${settingsTitle(page())}` : t("Settings");
          return (
            <Shell navLabel={t("Settings")} nav={<SettingsNav />} crumb={crumb()} title={title()} description={sub() ? undefined : settingsAbout(page())}>
              <Show when={isAdmin()} fallback={<Notice kind="warning">{t("Only administrators can open settings.")}</Notice>}>
                <Switch fallback={<Notice kind="warning">{t("Page not found")}</Notice>}>
                  <Match when={page() === "project"}><ProjectSettings /></Match>
                  <Match when={page() === "appearance"}><AppearanceSettings /></Match>
                  <Match when={page() === "data-model" && !sub()}><DataModel /></Match>
                  <Match when={page() === "data-model" && sub()} keyed>{c => <CollectionPage collection={c as string} />}</Match>
                  <Match when={page() === "policies" && !sub()}><Policies /></Match>
                  <Match when={page() === "policies" && sub()} keyed>{id => <PolicyPage id={id as string} />}</Match>
                  <Match when={page() === "translations"}><Translations /></Match>
                  <Match when={page() === "flows" && !sub()}><FlowsList /></Match>
                  <Match when={page() === "integrations"}><Integrations /></Match>
                  <Match when={page() === "mcp"}><MCPSettings /></Match>
                  <Match when={page() === "ai"}><AISettings /></Match>
                  <Match when={page() === "flows" && sub()} keyed>{id => <FlowPage id={id as string} />}</Match>
                  <Match when={page() === "activity"}><ActivityLog /></Match>
                  <Match when={page() === "logs"}><SystemLogs /></Match>
                </Switch>
              </Show>
            </Shell>
          );
        }}
      </Match>
      <Match when={route().name === "users"}>
        <Shell navLabel={t("Users")} nav={<UsersNav />} title={t("Users")} description={t("Everyone who can sign in, with their role and status.")}><Users /></Shell>
      </Match>
      <Match when={route().name === "files"}>
        <Shell navLabel={t("Folders")} nav={<FilesNav />} title={t("Files")} description={t("Images, documents and other uploads, organised in folders.")}><FileLibrary /></Shell>
      </Match>
      <Match when={route().name === "account"}>
        <Shell navLabel={t("Your account")} title={t("Your account")}><Account /></Shell>
      </Match>
      <Match when={route().name === "not-found"}>
        <Shell navLabel={t("Collections")} nav={<ContentNav />} title={t("Page not found")}>
          <EmptyState icon="search_off" title={t("Page not found")}
            action={<a class="btn btn-primary" href={BASE + "/content"}>{t("Go to content")}</a>}>
            {t("This address doesn't match a studio page.")}
          </EmptyState>
        </Shell>
      </Match>
    </Switch>
  );
}

export function App() {
  const route = createMemo(() => match(location()));
  // Deferred: load() flushes, and Solid's dev build refuses a flush inside onSettled.
  onSettled(() => { queueMicrotask(() => void load()); });

  // Anonymous visitors go to the login page, keeping where they wanted to go.
  const publicPage = () => ["login", "shared", "forgot-password", "reset-password", "accept-invite"].includes(route().name);
  const needLogin = () => state().kind === "anonymous" && !publicPage();
  createEffect(() => needLogin(), need => {
    if (need) navigate(`${BASE}/login?redirect=${encodeURIComponent(untrack(location))}`, { replace: true });
  });

  return (
    <>
    <Toaster />
    <Switch>
      <Match when={route().name === "shared" && route()}>{r => <SharedView id={(r() as { id: string }).id} />}</Match>
      <Match when={route().name === "forgot-password"}><ForgotPassword /></Match>
      <Match when={route().name === "reset-password" && route()}>{r => <SetPassword kind="reset" token={(r() as { token: string }).token} />}</Match>
      <Match when={route().name === "accept-invite" && route()}>{r => <SetPassword kind="invite" token={(r() as { token: string }).token} />}</Match>
      <Match when={state().kind === "loading"}>
        <div class="boot" aria-busy="true" role="status"><Mark size={40} /><span class="sr-only">{t("Loading…")}</span></div>
      </Match>
      <Match when={state().kind === "error" && state()}>
        {s => (
          <div class="grid place-items-center h-full p-4">
            <div class="grid gap-4 max-w-md">
              <Notice kind="danger" live>{t("Couldn't load the studio. {message}", { message: (s() as { message: string }).message })}</Notice>
              <button type="button" class="btn btn-primary" onClick={() => void load()}><Icon name="refresh" />{t("Retry")}</button>
            </div>
          </div>
        )}
      </Match>
      <Match when={route().name === "oauth" && state().kind !== "anonymous" && route()}>
        {r => <OAuthConsent query={(r() as { query: URLSearchParams }).query} />}
      </Match>
      <Match when={route().name === "login" && route()}>
        {r => <Login error={(r() as { error?: string }).error} redirect={(r() as { redirect?: string }).redirect} />}
      </Match>
      <Match when={state().kind === "no-app"}>
        <div class="grid place-items-center h-full p-4">
          <div class="grid gap-4 max-w-md">
            <h1 class="text-xl font-bold">{t("No studio access")}</h1>
            <Notice kind="warning">{t("Your account can use the API but not the studio. Ask an administrator for app access.")}</Notice>
            <button type="button" class="btn btn-secondary" onClick={() => void signOut()}>{t("Sign out")}</button>
          </div>
        </div>
      </Match>
      <Match when={state().kind === "ready"}>
        <Studio />
        <Show when={aiStatus()?.assistant.enabled}><AssistantDrawer open={assistantOpen()} onOpenChange={setAssistantOpen} /></Show>
      </Match>
    </Switch>
    </>
  );
}
