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
    port: 8080,
    proxy: {
      "/api": "http://localhost:8090",
      "/config.json": "http://localhost:8090",
    },
  },
  test: {
    environment: "jsdom",
    setupFiles: ["src/testing/setup.ts"],
  },
});
