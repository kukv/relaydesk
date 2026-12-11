import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import { ApiError } from "../../api/client";
import type { components } from "../../api/schema.gen";
import { useApp } from "../../app/AppProviders";

export type Me = components["schemas"]["Me"];

/** サインインしていない(トークンが無い・サーバが 401 を返した)ことを表すエラーか。 */
export function isUnauthenticated(error: unknown): boolean {
  return error instanceof ApiError && error.status === 401;
}

/**
 * セッションを確立し、ログイン中の利用者を返す。postSession は IdP の情報で利用者を登録・更新する
 * (確認済みメールも最新になる)ので、起動で 1 回だけ呼ぶ(staleTime: Infinity)。
 * トークンが無ければ送らずに 401 の ApiError で失敗させる(isUnauthenticated で /welcome へ回す)。
 */
export function useSession(): UseQueryResult<Me> {
  const { api, auth } = useApp();
  return useQuery({
    queryKey: ["session"],
    retry: false,
    staleTime: Infinity,
    queryFn: async (): Promise<Me> => {
      if ((await auth.getToken()) === null) {
        throw new ApiError(401, "unauthenticated", "not signed in");
      }
      const { data } = await api.POST("/api/session");
      if (data === undefined) {
        throw new Error("empty session response");
      }
      return data;
    },
  });
}
