import { useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { useApp } from "./AppProviders";
import { showNotice } from "./notice";

/** サインアウトしてウェルカム画面へ。アカウントのメニューと招待の画面(所属 0)で使う。 */
export function useSignOut(): () => Promise<void> {
  const { auth } = useApp();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  return async () => {
    try {
      await auth.signOut();
    } catch {
      showNotice("サインアウトできませんでした。時間をおいてもう一度お試しください");
      return;
    }
    // 先に画面を離れてから消す。表示中の画面が残ったまま消すと、その画面のクエリが取り直しに走る
    await navigate({ to: "/welcome", replace: true });
    queryClient.clear();
  };
}
