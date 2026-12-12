import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import { useApp } from "../../app/AppProviders";
import { Button } from "../../ui/Button";
import { Spinner } from "../../ui/Spinner";

/** IdP から戻ってきたところ。認可コードを処理し、終わったら onSignedIn を呼ぶ。 */
export function CallbackPage({
  onSignedIn,
  onBackToWelcome,
}: {
  onSignedIn: () => void;
  onBackToWelcome: () => void;
}) {
  const { auth } = useApp();
  const queryClient = useQueryClient();
  const started = useRef(false);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    // StrictMode の二重実行で認可コードを二度使わないようにする
    if (started.current) {
      return;
    }
    started.current = true;
    auth
      .handleCallback()
      .then(() => {
        // 前にサインインしていた人のデータを残さない
        queryClient.clear();
        onSignedIn();
      })
      .catch((error: unknown) => {
        console.error("signin callback failed", error);
        setFailed(true);
      });
  }, [auth, queryClient, onSignedIn]);
  if (failed) {
    return (
      <main className="flex min-h-svh flex-col items-center justify-center gap-4 bg-ground p-4 text-ink">
        <p className="m-0 text-ui">サインインを完了できませんでした。もう一度サインインしてください</p>
        <Button variant="secondary" onClick={onBackToWelcome}>
          ウェルカム画面に戻る
        </Button>
      </main>
    );
  }
  return (
    <main className="flex min-h-svh items-center justify-center bg-ground text-ink-sub">
      <Spinner />
    </main>
  );
}
