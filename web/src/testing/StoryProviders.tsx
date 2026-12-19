import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { Decorator } from "@storybook/react-vite";
import { useState, type ReactNode } from "react";
import type { Api } from "../api/client";
import { AppContextProvider } from "../app/AppProviders";
import type { Auth } from "../app/auth";
import { fakeApi, type FakeRoutes } from "./fakeApi";

const storyAuth = { getToken: () => Promise.resolve("story") } as unknown as Auth;
// Story では MCP を有効にして描く(アカウントのメニューの「接続中のアプリ」と、登録する URL が出る)
const storyMcpUrl = "https://mcp.relaydesk.example/mcp";

// auth は省略可。省略時は getToken だけを持つ偽物(サインインの処理などを描く Story は渡す)
export function StoryProviders({
  api,
  auth = storyAuth,
  children,
}: {
  api: Api;
  auth?: Auth;
  children: ReactNode;
}) {
  const [client] = useState(
    () => new QueryClient({ defaultOptions: { queries: { retry: false } } }),
  );
  return (
    <QueryClientProvider client={client}>
      <AppContextProvider api={api} auth={auth} mcpUrl={storyMcpUrl}>
        {children}
      </AppContextProvider>
    </QueryClientProvider>
  );
}

export function withApi(routes: FakeRoutes): Decorator {
  const api = fakeApi(routes);
  return (Story) => (
    <StoryProviders api={api}>
      <Story />
    </StoryProviders>
  );
}
