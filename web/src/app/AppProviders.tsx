import { QueryClientProvider, type QueryClient } from "@tanstack/react-query";
import { createContext, useContext, type ReactNode } from "react";
import type { Api } from "../api/client";
import type { Auth } from "./auth";
import { noopEvents, type ConnectWorkspaceEvents } from "./workspaceEvents";

/** mcpUrl は Claude などに登録する MCP の URL(/config.json の mcpUrl)。無ければ MCP(接続中のアプリ)は無効 */
export type AppContext = { api: Api; auth: Auth; events: ConnectWorkspaceEvents; mcpUrl?: string };

// events は省略可。省略時は何も接続しない(テストや Storybook 向け)
type AppContextProps = Omit<AppContext, "events"> & { events?: ConnectWorkspaceEvents };

const Context = createContext<AppContext | null>(null);

export function AppContextProvider({
  api,
  auth,
  events = noopEvents,
  mcpUrl,
  children,
}: AppContextProps & { children: ReactNode }) {
  return <Context.Provider value={{ api, auth, events, mcpUrl }}>{children}</Context.Provider>;
}

export function useApp(): AppContext {
  const value = useContext(Context);
  if (value === null) {
    throw new Error("AppContextProvider is missing");
  }
  return value;
}

export function AppProviders({
  api,
  auth,
  events,
  mcpUrl,
  queryClient,
  children,
}: AppContextProps & { queryClient: QueryClient; children: ReactNode }) {
  return (
    <QueryClientProvider client={queryClient}>
      <AppContextProvider api={api} auth={auth} events={events} mcpUrl={mcpUrl}>
        {children}
      </AppContextProvider>
    </QueryClientProvider>
  );
}
