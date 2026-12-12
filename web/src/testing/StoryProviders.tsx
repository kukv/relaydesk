import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { Decorator } from "@storybook/react-vite";
import { useState, type ReactNode } from "react";
import type { Api } from "../api/client";
import { AppContextProvider } from "../app/AppProviders";
import type { Auth } from "../app/auth";
import { fakeApi, type FakeRoutes } from "./fakeApi";

const storyAuth = { getToken: () => Promise.resolve("story") } as unknown as Auth;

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
      <AppContextProvider api={api} auth={auth}>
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
