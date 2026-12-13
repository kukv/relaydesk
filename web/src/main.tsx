import "@fontsource-variable/inter";
import "@fontsource-variable/noto-sans-jp";
import "./theme/index.css";

import { QueryClient } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { AppProviders } from "./app/AppProviders";
import { createAuth } from "./app/auth";
import { createServices } from "./app/createServices";
import { createAppRouter } from "./app/router";
import { loadConfig } from "./config";
import { activateTheme, getThemePref } from "./theme/theme";

// 保存したテーマ(既定は OS に従う)を描く前に付ける。設定の読み込みを待たずに付け、白い画面の一瞬を避ける
activateTheme(getThemePref());

async function bootstrap() {
  const cfg = await loadConfig();
  const auth = createAuth(cfg);
  const queryClient = new QueryClient({
    defaultOptions: { queries: { refetchOnWindowFocus: false } },
  });
  const router = createAppRouter();
  const { api, events } = createServices(auth, queryClient, router);

  createRoot(document.getElementById("root")!).render(
    <StrictMode>
      <AppProviders
        api={api}
        auth={auth}
        events={events}
        mcpEnabled={cfg.mcpEnabled === true}
        queryClient={queryClient}
      >
        <RouterProvider router={router} />
      </AppProviders>
    </StrictMode>,
  );
}

void bootstrap();
