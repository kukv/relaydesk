import { GitBranch } from "lucide-react";
import { useEffect, useRef } from "react";
import { ApiError } from "../../api/client";
import { Button } from "../../ui/Button";
import { EmptyState } from "../../ui/EmptyState";
import { Spinner } from "../../ui/Spinner";
import { useCompleteGithubApp } from "./useSettings";

const leftover = "GitHub に App が残っていれば、GitHub の設定から消してください";
const expired = `登録できませんでした。時間が経ちすぎたか、別のタブで登録済みかもしれません。設定からやり直してください。App の持ち主が、実装用の App と違うときも登録できません。${leftover}`;

function failedMessage(error: unknown): string {
  if (error instanceof ApiError && error.status === 400) return expired;
  if (error instanceof ApiError && error.status === 403) return "App を登録する権限がありません";
  if (error instanceof ApiError && error.status === 409) return `この用途の GitHub App はすでに登録されています。${leftover}`;
  return "登録できませんでした。時間をおいてもう一度試してください";
}

const icon = <GitBranch aria-hidden="true" className="size-7" strokeWidth={1.6} />;

/**
 * GitHub で App を作った後の戻り(/github/app-created)。code・state を App の登録に変え、
 * 成功したら onDone に登録したワークスペースの ID を渡す。失敗したら文と「ワークスペースへ戻る」を出す。
 */
export function GithubAppCreatedPage({
  code,
  state,
  onDone,
  onBack,
}: {
  code?: string;
  state?: string;
  onDone: (workspaceId: string) => void;
  onBack: () => void;
}) {
  const complete = useCompleteGithubApp();
  const started = useRef(false);
  const { mutate } = complete;
  const missing = code === undefined || state === undefined;
  useEffect(() => {
    // code と state は 1 回しか使えないので、StrictMode の二重実行でも 1 回だけ送る
    if (code === undefined || state === undefined || started.current) return;
    started.current = true;
    mutate({ code, state }, { onSuccess: ({ workspaceId }) => onDone(workspaceId) });
  }, [code, state, mutate, onDone]);

  let body;
  if (missing || complete.isError) {
    // 登録中(status)から失敗に変わったことを読み上げる
    body = (
      <div role="alert">
        <EmptyState
          icon={icon}
          title={missing ? expired : failedMessage(complete.error)}
          action={
            <Button variant="secondary" onClick={onBack}>
              ワークスペースへ戻る
            </Button>
          }
        />
      </div>
    );
  } else {
    body = (
      <div role="status" className="flex flex-col items-center gap-3 p-6 text-ink-sub">
        <Spinner decorative />
        <p className="m-0 text-ui">GitHub App を登録しています…</p>
      </div>
    );
  }

  return (
    <main className="min-h-svh bg-ground p-4 text-ink">
      <div className="mx-auto flex max-w-lg flex-col gap-4 pt-10">
        <h1 className="m-0 text-lg font-semibold">GitHub 連携</h1>
        {body}
      </div>
    </main>
  );
}
