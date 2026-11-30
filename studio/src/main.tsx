import { Button } from "@kobalte/core/button";
import { render } from "@solidjs/web";
import { createSignal, onSettled } from "solid-js";
import { createAuth } from "./auth";
import { AuthPanel } from "./AuthPanel";
import { BrowserPanel } from "./BrowserPanel";
import { SchemaPanel } from "./SchemaPanel";
import { apiRoutes } from "./routes";
import "./studio.css";

type Check =
  | { kind: "checking" }
  | { kind: "ready" }
  | { kind: "error"; message: string };

function describe(check: Check): string {
  switch (check.kind) {
    case "checking": return "Checking the connection…";
    case "ready": return "Ready. The API can reach the database and storage.";
    case "error": return check.message;
  }
}

function ConnectionPanel() {
  const [result, setResult] = createSignal<Check>({ kind: "checking" });
  let current: AbortController | undefined;

  async function check() {
    if (current) return;
    const controller = new AbortController();
    current = controller;
    setResult({ kind: "checking" });
    const timer = window.setTimeout(() => controller.abort(), 10000);
    let next: Check;
    try {
      const response = await fetch(apiRoutes.ready, {
        cache: "no-store", redirect: "error", signal: controller.signal,
      });
      next = response.ok
        ? { kind: "ready" }
        : { kind: "error", message: `Not ready (HTTP ${response.status}). Check the API, database and storage, then retry.` };
    } catch {
      next = { kind: "error", message: controller.signal.aborted
        ? "The readiness check timed out. Retry when the API is reachable."
        : "Could not reach the API. Check your connection, then retry." };
    } finally {
      window.clearTimeout(timer);
    }
    if (current === controller) {
      current = undefined;
      setResult(next);
    }
  }

  onSettled(() => {
    void check();
    return () => { current?.abort(); current = undefined; };
  });

  return (
    <section class="sidebar-panel connection-panel" aria-labelledby="connection-title">
      <h2 id="connection-title">Service connection</h2>
      <p>Check whether this Tsuzuri installation is ready to serve requests.</p>
      <p class="result" role="status" aria-atomic="true" data-state={result().kind}>
        {describe(result())}
      </p>
      <Button type="button" aria-disabled={result().kind === "checking" ? "true" : "false"} onClick={check}>
        {result().kind === "error" ? "Retry connection" : "Check connection"}
      </Button>
    </section>
  );
}

function Studio() {
  const auth = createAuth();
  return (
    <div class="studio-shell">
      <a class="skip-link" href="#studio-content">Skip to content</a>
      <aside class="studio-sidebar" aria-label="Studio controls">
        <div class="brand">
          <span class="brand-mark" aria-hidden="true">T</span>
          <div>
            <strong>Tsuzuri</strong>
            <span>Content Studio</span>
          </div>
        </div>
        <AuthPanel auth={auth} />
        <ConnectionPanel />
      </aside>
      <main class="studio-workspace" id="studio-content" tabindex="-1">
        <header class="workspace-header">
          <div>
            <p class="eyebrow">Content workspace</p>
            <h1>Tsuzuri Studio</h1>
          </div>
          <p class="workspace-context">Draft, review, and publish from one place.</p>
        </header>
        <BrowserPanel auth={auth} />
        <details class="schema-inspector" open>
          <summary>
            <span>Schema &amp; permissions</span>
            <small>Fields visible to the current role</small>
          </summary>
          <SchemaPanel auth={auth} />
        </details>
      </main>
    </div>
  );
}

render(() => <Studio />, document.getElementById("studio")!);
