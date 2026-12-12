import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import type { components } from "../../api/schema.gen";
import { useApp } from "../../app/AppProviders";

export type MyInvitation = components["schemas"]["MyInvitation"];

/** 自分宛ての招待。キー `["my-invitations"]`(ワークスペースに属さない)。招待の画面とアカウントのメニューの件数で使う。 */
export function useMyInvitations(): UseQueryResult<MyInvitation[]> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["my-invitations"],
    queryFn: async () => {
      const { data } = await api.GET("/api/me/invitations");
      if (data === undefined) {
        throw new Error("empty invitations response");
      }
      return data;
    },
  });
}
