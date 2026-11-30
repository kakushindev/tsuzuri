// Public pages (BRAND.md §9): the share viewer, password reset and
// invitation acceptance. They work without a session.
import type { JSX } from "@solidjs/web";
import { createSignal, For, onSettled, Show } from "solid-js";
import { Icon } from "../components/Icon.tsx";
import { Notice } from "../components/Notice.tsx";
import { ApiError, get, request } from "../lib/api.ts";
import { t } from "../lib/i18n.ts";
import { BASE } from "../lib/router.ts";
import { project } from "../lib/session.ts";

const errorText = (e: unknown) => (e instanceof ApiError ? e.message : e instanceof Error ? e.message : String(e));

export function PublicFrame(props: { title: string; children: JSX.Element }) {
  const name = () => project()?.project_name ?? "Tsuzuri";
  return (
    <div class="min-h-full grid place-items-center p-4 bg-bg-normal">
      <main id="main" class="card w-full max-w-[560px] p-8 grid gap-6 max-[600px]:p-4">
        <div class="public-logo">
          <span class="tile" aria-hidden="true">{name().slice(0, 1).toUpperCase()}</span>
          <div><strong>{name()}</strong></div>
        </div>
        <h1 class="text-xl font-bold font-display m-0">{props.title}</h1>
        {props.children}
      </main>
    </div>
  );
}

type Info = { name: string | null; collection: string; password: boolean; valid: boolean; reason: string | null };
type View = { name: string | null; collection: string; item: Record<string, unknown>; fields: Array<{ field: string; type: string }> };

export function SharedView(props: { id: string }) {
  const [info, setInfo] = createSignal<Info | undefined>();
  const [view, setView] = createSignal<View | undefined>();
  const [error, setError] = createSignal<string | undefined>();
  let password: HTMLInputElement | undefined;
  async function open() {
    setError(undefined);
    try { setView((await request<View>(`/shares/${props.id}/view`, { method: "POST", body: { password: password?.value ?? "" }, quiet401: true })).data); }
    catch (e) { setError(errorText(e)); password?.select(); }
  }
  onSettled(() => {
    get<Info>(`/shares/${props.id}/info`).then(i => { setInfo(i); if (i.valid && !i.password) void open(); }, e => setError(errorText(e)));
  });
  const label = (f: string) => f.replace(/[_-]+/g, " ").replace(/^\w/, c => c.toUpperCase());
  return (
    <PublicFrame title={view()?.name ?? info()?.name ?? t("Shared item")}>
      <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
      <Show when={info() && !info()!.valid}><Notice kind="warning">{info()!.reason}</Notice></Show>
      <Show when={info()?.valid && info()?.password && !view()}>
        <form class="grid gap-4" onSubmit={e => { e.preventDefault(); void open(); }}>
          <div class="field">
            <label class="field-label" for="share-password">{t("Password")}</label>
            <input ref={password} id="share-password" type="password" class="input" required autocomplete="off" />
          </div>
          <button type="submit" class="btn btn-primary">{t("Open")}</button>
        </form>
      </Show>
      <Show when={view()}>{v => (
        <dl class="grid gap-4 m-0">
          <For each={v().fields.filter(f => f.field in v().item)}>{f => (
            <div class="grid gap-1">
              <dt class="field-label">{label(f.field)}</dt>
              <dd class="m-0 whitespace-pre-wrap break-words">{(() => { const x = v().item[f.field]; return x === null || x === undefined || x === "" ? "--" : typeof x === "object" ? JSON.stringify(x) : String(x); })()}</dd>
            </div>
          )}</For>
        </dl>
      )}</Show>
    </PublicFrame>
  );
}

export function ForgotPassword() {
  const [sent, setSent] = createSignal(false);
  const [error, setError] = createSignal<string | undefined>();
  let email!: HTMLInputElement;
  return (
    <PublicFrame title={t("Reset your password")}>
      <Show when={!sent()} fallback={<Notice kind="success" live>{t("If that address has an account, we've sent it a link. Check your email.")}</Notice>}>
        <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
        <form class="grid gap-4" onSubmit={e => { e.preventDefault(); void request("/auth/password/request", { method: "POST", body: { email: email.value } }).then(() => setSent(true), x => setError(errorText(x))); }}>
          <div class="field">
            <label class="field-label" for="forgot-email">{t("Email")}</label>
            <input ref={email} id="forgot-email" type="email" class="input" required autocomplete="username" />
          </div>
          <button type="submit" class="btn btn-primary">{t("Send reset link")}</button>
        </form>
      </Show>
      <a href={`${BASE}/login`}>{t("Back to sign in")}</a>
    </PublicFrame>
  );
}

/** Reset password and accept invitation share one form. */
export function SetPassword(props: { token: string; kind: "reset" | "invite" }) {
  const [done, setDone] = createSignal(false);
  const [error, setError] = createSignal<string | undefined>();
  let pw!: HTMLInputElement, again!: HTMLInputElement;
  async function submit() {
    if (pw.value !== again.value) { setError(t("The passwords don't match.")); again.select(); return; }
    try {
      await request(props.kind === "reset" ? "/auth/password/reset" : "/users/invite/accept", { method: "POST", body: { token: props.token, password: pw.value } });
      setDone(true);
    } catch (e) { setError(errorText(e)); }
  }
  return (
    <PublicFrame title={props.kind === "reset" ? t("Choose a new password") : t("Welcome! Choose your password")}>
      <Show when={!done()} fallback={<>
        <Notice kind="success" live>{props.kind === "reset" ? t("Your password is changed.") : t("Your account is ready.")}</Notice>
        <a class="btn btn-primary" href={`${BASE}/login`}><Icon name="login" />{t("Sign in")}</a>
      </>}>
        <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
        <form class="grid gap-4" onSubmit={e => { e.preventDefault(); void submit(); }}>
          <div class="field">
            <label class="field-label" for="new-password">{t("New password")}</label>
            <input ref={pw} id="new-password" type="password" class="input" required minlength="12" autocomplete="new-password" aria-describedby="new-password-hint" />
            <span id="new-password-hint" class="field-hint">{t("At least 12 characters.")}</span>
          </div>
          <div class="field">
            <label class="field-label" for="repeat-password">{t("Repeat the password")}</label>
            <input ref={again} id="repeat-password" type="password" class="input" required autocomplete="new-password" />
          </div>
          <button type="submit" class="btn btn-primary">{t("Save password")}</button>
        </form>
      </Show>
    </PublicFrame>
  );
}
