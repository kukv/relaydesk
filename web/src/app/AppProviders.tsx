import { QueryClientProvider, type QueryClient } from "@tanstack/react-query";
import { createContext, useContext, type ReactNode } from "react";
import type { Api } from "../api/client";
import type { Auth } from "./auth";
import { noopEvents, type ConnectWorkspaceEvents } from "./workspaceEvents";

export type AppContext = { api: Api; auth: Auth; events: ConnectWorkspaceEvents };

// events は省略可。省略時は何も接続しない(テストや Storybook 向け)
type AppContextProps = Omit<AppContext, "events"> & { events?: ConnectWorkspaceEvents };

const Context = createContext<AppContext | null>(null);

export function AppContextProvider({
  api,
  auth,
  events = noopEvents,
  children,
}: AppContextProps & { children: ReactNode }) {
  return <Context.Provider value={{ api, auth, events }}>{children}</Context.Provider>;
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
  queryClient,
  children,
}: AppContextProps & { queryClient: QueryClient; children: ReactNode }) {
  return (
    <QueryClientProvider client={queryClient}>
      <AppContextProvider api={api} auth={auth} events={events}>
        {children}
      </AppContextProvider>
    </QueryClientProvider>
  );
}
