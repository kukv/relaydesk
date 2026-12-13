/// <reference types="vitest/config" />
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";
import { woff2Only } from "./vite-plugins/woff2Only.ts";

export default defineConfig({
  plugins: [woff2Only(), react(), tailwindcss()],
  build: {
    // フォントは base64 で CSS に埋め込まず、別ファイルのまま配る
    assetsInlineLimit: (file) => (/\.woff2?$/.test(file) ? false : undefined),
  },
  server: {
    // 既定(localhost)は環境によって ::1 だけで待ち受け、ブラウザから localhost:8080 に届かないことがある。
    // IPv4 で待ち受ける(IdP の redirect URI の localhost:8080 はそのまま届く)
    host: "127.0.0.1",
    port: 8080,
    proxy: {
      "/api": "http://localhost:8090",
      "/config.json": "http://localhost:8090",
      // MCP と OAuth の口。承認画面(/oauth/consent)は SPA の経路なので proxy しない
      "^/oauth/(authorize|token|register|revoke)": "http://localhost:8090",
      "/.well-known": "http://localhost:8090",
      "/mcp": "http://localhost:8090",
    },
  },
  test: {
    environment: "jsdom",
    setupFiles: ["src/testing/setup.ts"],
  },
});
