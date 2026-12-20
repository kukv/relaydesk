import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import type { components } from "../../api/schema.gen";
import { useApp } from "../../app/AppProviders";

export type OAuthConnection = components["schemas"]["OAuthConnection"];

/** 自分の MCP に接続中のアプリ。キー `["oauth-connections"]`(ワークスペースに属さない)。 */
export function useOAuthConnections(): UseQueryResult<OAuthConnection[]> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["oauth-connections"],
    queryFn: async () => {
      const { data } = await api.GET("/api/me/oauth-connections");
      if (data === undefined) {
        throw new Error("empty oauth-connections response");
      }
      return data;
    },
  });
}
