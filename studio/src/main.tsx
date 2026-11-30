import { render } from "@solidjs/web";
import { App } from "./App.tsx";
import { interceptLinks } from "./lib/router.ts";
import "./styles.css";

const root = document.getElementById("studio")!;
interceptLinks(root);
render(() => <App />, root);
