import { defineConfig } from "vite";
import tailwindcss from "@tailwindcss/vite";
import solid from "@solidjs/vite-plugin";

export default defineConfig({
  plugins: [solid(), tailwindcss()],
  build: { assetsDir: "studio-static" },
  server: { proxy: { "/readyz": "http://127.0.0.1:8080", "/api": "http://127.0.0.1:8080", "/assets": "http://127.0.0.1:8080", "/websocket": { target: "ws://127.0.0.1:8080", ws: true } } },
});
