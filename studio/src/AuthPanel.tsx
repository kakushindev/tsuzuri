import { Button } from "@kobalte/core/button";
import { flush, onSettled, Show } from "solid-js";
import type { Auth } from "./auth";

export function AuthPanel(props: { auth: Auth }) {
  let emailInput: HTMLInputElement | undefined;
  let passwordInput: HTMLInputElement | undefined;
  let signOutButton: HTMLButtonElement | undefined;

  onSettled(() => {
    void props.auth.restore();
    return () => props.auth.dispose();
  });

  async function signIn(event: SubmitEvent) {
    event.preventDefault();
    if (props.auth.busy()) return;
    const form = event.currentTarget as HTMLFormElement;
    const data = new FormData(form);
    const email = String(data.get("email") ?? "").trim();
    const password = String(data.get("password") ?? "");
    const signedIn = await props.auth.signIn(email, password);
    flush(); // Render the next view before moving focus into it.
    if (signedIn) {
      signOutButton?.focus();
    } else if (passwordInput?.isConnected) {
      passwordInput.value = "";
      passwordInput.focus();
    }
  }

  async function signOut() {
    if (props.auth.busy()) return;
    if (!(await props.auth.signOut())) return;
    flush();
    emailInput?.focus();
  }

  function signedIn() {
    const session = props.auth.session();
    return session.kind === "signed-in" ? session.identity : undefined;
  }

  return (
    <section class="sidebar-panel account-panel" aria-labelledby="account-title">
      <h2 id="account-title">Account</h2>
      <p class="result" id="account-status" role="status" aria-atomic="true" data-state={props.auth.status().state}>
        {props.auth.status().message}
      </p>
      <Show when={signedIn()} fallback={
        <Show when={props.auth.session().kind === "anonymous"}>
          <form class="sign-in" aria-labelledby="sign-in-title" onSubmit={signIn}>
            <h3 id="sign-in-title">Sign in</h3>
            <label for="sign-in-email">Email</label>
            <input id="sign-in-email" ref={el => (emailInput = el)} name="email" type="email" autocomplete="username"
              required maxlength={254} spellcheck={false} aria-describedby="account-status" />
            <label for="sign-in-password">Password</label>
            <input id="sign-in-password" ref={el => (passwordInput = el)} name="password" type="password"
              autocomplete="current-password" required aria-describedby="account-status" />
            <Button type="submit" aria-disabled={props.auth.busy() ? "true" : "false"}>Sign in</Button>
          </form>
        </Show>
      }>{identity => (
        <div class="signed-in">
          <p id="account-identity">Signed in as <strong>{identity().email}</strong> ({identity().role})</p>
          <Button type="button" ref={el => (signOutButton = el)} aria-describedby="account-identity"
            aria-disabled={props.auth.busy() ? "true" : "false"} onClick={signOut}>Sign out</Button>
        </div>
      )}</Show>
    </section>
  );
}
