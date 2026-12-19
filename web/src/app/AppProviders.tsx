import { QueryClientProvider, type QueryClient } from "@tanstack/react-query";
import { createContext, useContext, type ReactNode } from "react";
import type { Api } from "../api/client";
import type { Auth } from "./auth";
import { noopEvents, type ConnectWorkspaceEvents } from "./workspaceEvents";

/** mcpEnabled は MCP(接続中のアプリ)が有効か(/config.json に mcpUrl があるか) */
export type AppContext = { api: Api; auth: Auth; events: ConnectWorkspaceEvents; mcpEnabled: boolean };

// events は省略可。省略時は何も接続しない(テストや Storybook 向け)。mcpEnabled も省略可で、省略時は有効
type AppContextProps = Omit<AppContext, "events" | "mcpEnabled"> & {
  events?: ConnectWorkspaceEvents;
  mcpEnabled?: boolean;
};

const Context = createContext<AppContext | null>(null);

export function AppContextProvider({
  api,
  auth,
  events = noopEvents,
  mcpEnabled = true,
  children,
}: AppContextProps & { children: ReactNode }) {
  return <Context.Provider value={{ api, auth, events, mcpEnabled }}>{children}</Context.Provider>;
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
  mcpEnabled,
  queryClient,
  children,
}: AppContextProps & { queryClient: QueryClient; children: ReactNode }) {
  return (
    <QueryClientProvider client={queryClient}>
      <AppContextProvider api={api} auth={auth} events={events} mcpEnabled={mcpEnabled}>
        {children}
      </AppContextProvider>
    </QueryClientProvider>
  );
}
