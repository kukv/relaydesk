import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import type { components } from "../../api/schema.gen";
import { useApp } from "../../app/AppProviders";
import type { Member } from "./useMembers";

export type ServiceAccount = components["schemas"]["ServiceAccount"];

/** 管理者が作ったサービスアカウント(作成順)。削除済みも、過去の名前を出すために含む。 */
export function useServiceAccounts(workspaceId: string): UseQueryResult<ServiceAccount[]> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["service-accounts", workspaceId],
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/service-accounts", {
        params: { path: { workspaceId } },
      });
      if (data === undefined) {
        throw new Error("empty service accounts response");
      }
      return data;
    },
  });
}

/**
 * メンバーに、削除済みのサービスアカウントを足したもの。過去の行為者の名前を出すためだけに使う
 * (担当者や参加者の候補には渡さない)。
 */
export function withDeletedServiceAccounts(members: Member[], accounts: ServiceAccount[]): Member[] {
  return [
    ...members,
    ...accounts
      .filter((a) => a.deleted)
      .map((a) => ({
        principal: { kind: "user" as const, id: a.id },
        displayName: a.name,
        role: "member" as const,
        serviceAccount: true,
        automation: false,
      })),
  ];
}
