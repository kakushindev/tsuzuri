import { createSignal, For, onSettled, Show } from "solid-js";
import { Icon } from "../components/Icon.tsx";
import { Notice } from "../components/Notice.tsx";
import { ApiError, get } from "../lib/api.ts";
import { loginError, t } from "../lib/i18n.ts";
import { BASE, navigate, safeRedirect } from "../lib/router.ts";
import { project, signIn, state } from "../lib/session.ts";

type Provider = { name: string; label: string; icon: string | null; driver: string };
type Options = { providers: Provider[]; disableDefault: boolean };

/** The default art: a Thread Amber stitch over Kakushin Blue fields. */
function Art() {
  return (
    <svg viewBox="0 0 600 800" preserveAspectRatio="xMidYMid slice" aria-hidden="true">
      <rect width="600" height="800" fill="var(--theme--public--art--background)" />
      <g fill="var(--theme--public--art--primary)">
        <rect x="80" y="120" width="200" height="200" rx="24" opacity=".9" />
        <rect x="320" y="260" width="180" height="180" rx="24" opacity=".55" />
        <rect x="140" y="480" width="240" height="160" rx="24" opacity=".35" />
      </g>
      <path class="thread" d="M40 700 C 180 560, 120 420, 300 380 S 520 220, 560 80" fill="none"
        stroke="var(--theme--public--art--secondary)" stroke-width="6" stroke-linecap="round" stroke-dasharray="14 12" />
    </svg>
  );
}

export function Login(props: { error?: string; redirect?: string }) {
  const [options, setOptions] = createSignal<Options | undefined>();
  const [loadError, setLoadError] = createSignal<string | undefined>();
  const [error, setError] = createSignal<string | undefined>(props.error ? loginError(props.error) : undefined);
  const [busy, setBusy] = createSignal(false);
  const [needsOTP, setNeedsOTP] = createSignal(false);
  let email!: HTMLInputElement, password!: HTMLInputElement, otp: HTMLInputElement | undefined;

  onSettled(() => {
    get<Options>("/auth").then(setOptions, (e: Error) => setLoadError(e.message));
    const s = state();
    if (s.kind === "ready") navigate(safeRedirect(props.redirect), { replace: true });
    if (s.kind === "no-app") setError(loginError("no_app_access"));
  });

  const local = () => options() && !options()!.disableDefault;
  const providers = () => options()?.providers ?? [];

  async function submit(e: SubmitEvent) {
    e.preventDefault();
    if (busy()) return;
    setBusy(true);
    setError(undefined);
    try {
      await signIn(email.value, password.value, otp?.value);
      const s = state();
      if (s.kind === "no-app") setError(loginError("no_app_access"));
      else if (s.kind === "ready") navigate(safeRedirect(props.redirect), { replace: true });
    } catch (err) {
      const code = err instanceof ApiError ? err.code : "generic";
      if (code === "otp_required") {
        setNeedsOTP(true);
        queueMicrotask(() => otp?.focus());
      } else {
        setError(loginError(code));
        if (code === "invalid_otp") otp?.select();
        else password.select();
      }
    } finally {
      setBusy(false);
    }
  }

  const ssoHref = (p: Provider) => `/api/v1/auth/login/${encodeURIComponent(p.name)}?redirect=${encodeURIComponent(safeRedirect(props.redirect))}`;
  const name = () => project()?.project_name ?? "Tsuzuri";

  return (
    <div class="public">
      <main class="public-form" id="main">
        <div class="public-logo">
          <span class="tile" aria-hidden="true">{name().slice(0, 1).toUpperCase()}</span>
          <div>
            <strong>{name()}</strong>
            <Show when={project()?.project_descriptor}>{d => <small>{d()}</small>}</Show>
          </div>
        </div>
        <div class="content">
          <h1 class="text-[20px] leading-7 font-bold font-display">{t("Sign in")}</h1>
          <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
          <Show when={loadError()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
          <Show when={options()}>
            <Show when={providers().length > 0}>
              <div class="grid gap-3">
                <For each={providers()}>
                  {p => (
                    <a class={"btn btn-block " + (local() ? "btn-secondary" : "btn-primary")} href={ssoHref(p)}>
                      <Icon name={p.icon ?? "key"} />{t("Sign in with {provider}", { provider: p.label })}
                    </a>
                  )}
                </For>
              </div>
            </Show>
            <Show when={local() && providers().length > 0}><div class="divider-or">{t("or")}</div></Show>
            <Show when={local()}>
              <form class="grid gap-5" onSubmit={submit} aria-busy={busy() ? "true" : "false"}>
                <div class="field">
                  <label class="field-label" for="login-email">{t("Email")}</label>
                  <input ref={email} id="login-email" class="input" type="email" name="email" autocomplete="username" required
                    aria-invalid={error() ? "true" : undefined} />
                </div>
                <div class="field">
                  <label class="field-label" for="login-password">{t("Password")}</label>
                  <input ref={password} id="login-password" class="input" type="password" name="password" autocomplete="current-password" required
                    aria-invalid={error() ? "true" : undefined} />
                </div>
                <Show when={needsOTP()}>
                  <div class="field">
                    <label class="field-label" for="login-otp">{t("One-time code")}</label>
                    <input ref={otp} id="login-otp" class="input mono" inputmode="numeric" autocomplete="one-time-code" pattern="[0-9]{6}"
                      maxlength="6" required aria-describedby="login-otp-hint" />
                    <span id="login-otp-hint" class="field-hint">{t("Enter the 6-digit code from your authenticator app.")}</span>
                  </div>
                </Show>
                <button type="submit" class="btn btn-primary btn-block" aria-disabled={busy() ? "true" : undefined}>
                  {busy() ? t("Signing in…") : t("Sign in")}
                </button>
                <a href={`${BASE}/forgot-password`}>{t("Forgot your password?")}</a>
              </form>
            </Show>
            <Show when={!local() && providers().length === 0}><Notice kind="warning">{t("Sign-in is turned off for this project. Ask an administrator to enable a sign-in method.")}</Notice></Show>
          </Show>
        </div>
        <footer class="public-footer">
          <Show when={project()?.public_note}>{n => <p class="m-0 whitespace-pre-line">{n()}</p>}</Show>
          <Show when={project()?.powered_by !== false}><span>{t("Powered by Tsuzuri")}</span></Show>
        </footer>
      </main>
      <div class="public-art"><Art /></div>
    </div>
  );
}
