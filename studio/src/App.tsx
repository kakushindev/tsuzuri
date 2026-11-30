import { createEffect, createMemo, Match, onSettled, Show, Switch, untrack } from "solid-js";
import { Icon } from "./components/Icon.tsx";
import { EmptyState, Notice } from "./components/Notice.tsx";
import { lang, t } from "./lib/i18n.ts";
import { BASE, location, match, navigate } from "./lib/router.ts";
import { collections, load, signOut, state } from "./lib/session.ts";
import { Account } from "./pages/Account.tsx";
import { Login } from "./pages/Login.tsx";
import { AppearanceSettings, ProjectSettings, SettingsNav, settingsTitle } from "./pages/Settings.tsx";
import { CollectionPage, collectionTitle, DataModel } from "./pages/DataModel.tsx";
import { Policies, PolicyPage } from "./pages/Policies.tsx";
import { Translations } from "./pages/Translations.tsx";
import { Users } from "./pages/Users.tsx";
import { ContentNav } from "./shell/ContentNav.tsx";
import { label } from "./shell/treeLogic.ts";
import { Shell } from "./shell/Shell.tsx";

function Later(props: { name: string; step: string }) {
  return (
    <EmptyState icon="construction" title={props.name}>
      {t("{name} arrives in step {step} of the v2 build.", { name: props.name, step: props.step })}
    </EmptyState>
  );
}

function Studio() {
  const route = createMemo(() => match(location()));
  const isAdmin = () => { const s = state(); return s.kind === "ready" && s.access.admin; };

  const contentPage = () => {
    const r = route();
    if (r.name !== "content") return null;
    const known = r.collection ? collections().find(c => c.collection === r.collection) : undefined;
    return { r, known };
  };

  return (
    <Switch>
      <Match when={route().name === "content" && contentPage()}>
        {p => (
          <Shell navLabel={t("Collections")} nav={<ContentNav />}
            crumb={p().r.collection ? t("Content") : undefined}
            title={p().r.collection ? label(p().r.collection!, p().known?.meta?.translations, lang()) : t("Content")}
            sidebar={[{ id: "info", icon: "info", title: t("Information"), open: true,
              body: <p class="m-0">{t("Pick a collection in the navigation to browse its items.")}</p> }]}>
            <Show when={p().r.collection} fallback={
              <EmptyState icon="box" title={t("Pick a collection")}>
                {collections().length ? t("Choose a collection in the navigation to browse its items.") : t("No collections yet")}
              </EmptyState>
            }>
              <Show when={p().known} fallback={<Notice kind="warning">{t("This collection doesn't exist or you can't read it.")}</Notice>}>
                <Later name={t("The content browser")} step="11" />
              </Show>
            </Show>
          </Shell>
        )}
      </Match>
      <Match when={route().name === "settings" && route()}>
        {r => {
          const page = () => (r() as { page: string }).page;
          const sub = () => (r() as { sub?: string }).sub;
          const title = () => page() === "data-model" && sub() ? collectionTitle(sub()!) : page() === "policies" && sub() ? t("Policy") : settingsTitle(page());
          const crumb = () => sub() ? `${t("Settings")} › ${settingsTitle(page())}` : t("Settings");
          return (
            <Shell navLabel={t("Settings")} nav={<SettingsNav />} crumb={crumb()} title={title()}>
              <Show when={isAdmin()} fallback={<Notice kind="warning">{t("Only administrators can open settings.")}</Notice>}>
                <Switch fallback={<Notice kind="warning">{t("Page not found")}</Notice>}>
                  <Match when={page() === "project"}><ProjectSettings /></Match>
                  <Match when={page() === "appearance"}><AppearanceSettings /></Match>
                  <Match when={page() === "data-model" && !sub()}><DataModel /></Match>
                  <Match when={page() === "data-model" && sub()} keyed>{c => <CollectionPage collection={c as string} />}</Match>
                  <Match when={page() === "policies" && !sub()}><Policies /></Match>
                  <Match when={page() === "policies" && sub()} keyed>{id => <PolicyPage id={id as string} />}</Match>
                  <Match when={page() === "translations"}><Translations /></Match>
                </Switch>
              </Show>
            </Shell>
          );
        }}
      </Match>
      <Match when={route().name === "users"}>
        <Shell navLabel={t("User directory")} nav={<></>} title={t("User directory")}><Users /></Shell>
      </Match>
      <Match when={route().name === "files"}>
        <Shell navLabel={t("File library")} nav={<></>} title={t("File library")}><Later name={t("The file library")} step="12" /></Shell>
      </Match>
      <Match when={route().name === "account"}>
        <Shell navLabel={t("Your account")} nav={<></>} title={t("Your account")}><Account /></Shell>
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
  onSettled(() => { void load(); });

  // Anonymous visitors go to the login page, keeping where they wanted to go.
  const needLogin = () => state().kind === "anonymous" && route().name !== "login";
  createEffect(() => needLogin(), need => {
    if (need) navigate(`${BASE}/login?redirect=${encodeURIComponent(untrack(location))}`, { replace: true });
  });

  return (
    <Switch>
      <Match when={state().kind === "loading"}>
        <div class="grid place-items-center h-full" aria-busy="true" role="status">{t("Loading…")}</div>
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
      </Match>
    </Switch>
  );
}
