import { useMutation, useQueryClient } from "@tanstack/react-query";
import { GitBranch } from "lucide-react";
import { useEffect, useRef } from "react";
import { ApiError } from "../../api/client";
import type { components } from "../../api/schema.gen";
import { useApp } from "../../app/AppProviders";
import { Button } from "../../ui/Button";
import { cx } from "../../ui/cx";
import { EmptyState } from "../../ui/EmptyState";
import { Spinner } from "../../ui/Spinner";
import { useWorkspace } from "../workspace/useWorkspaces";
import { accountTypeLabels } from "./GithubSection";

type Candidate = components["schemas"]["GitHubInstallCandidate"];

const noIntent = "インストールを始めた操作が見つかりません。GitHub 連携の設定からやり直してください";

function verifyFailedMessage(error: unknown): string {
  if (error instanceof ApiError && error.status === 400) {
    return noIntent;
  }
  return "GitHub のアカウントを確かめられませんでした。GitHub 連携の設定からやり直してください";
}

function installFailedMessage(error: unknown): string {
  if (error instanceof ApiError && error.status === 400) {
    return noIntent;
  }
  if (error instanceof ApiError && error.status === 403) {
    return "この GitHub アカウントからはこのインストールにアクセスできません";
  }
  if (error instanceof ApiError && error.status === 409) {
    return "このインストールはほかのワークスペースにつながっています";
  }
  return "つなげませんでした。時間をおいてもう一度試してください";
}

const bindable = (c: Candidate) => !c.boundHere && !c.boundElsewhere;

/** 戻りのクエリの installation_id がつなげる候補にあれば、それを先頭にする(つなぐのは利用者が押してから)。 */
export function orderCandidates(candidates: Candidate[], installationId: string | undefined): Candidate[] {
  const picked = candidates.find((c) => String(c.id) === installationId && bindable(c));
  return picked === undefined ? candidates : [picked, ...candidates.filter((c) => c !== picked)];
}

const icon = <GitBranch aria-hidden="true" className="size-7" strokeWidth={1.6} />;

/** どのワークスペースにつなぐかを出す。名前を読めるまでは名前なしの文にする。 */
function CandidatesHeading({ workspaceId }: { workspaceId: string }) {
  const name = useWorkspace(workspaceId).data?.name;
  return (
    <p className="m-0 text-ui text-ink-sub">
      {name === undefined
        ? "ワークスペースにつなぐインストールを選んでください"
        : `「${name}」につなぐインストールを選んでください`}
    </p>
  );
}

/**
 * GitHub から戻ってきたところ(/github/callback)。code を確かめて候補を出し、選んだインストールをワークスペースにつなぐ。
 * つないだら onBound に、そのワークスペースの ID を渡す。
 */
export function GithubCallbackPage({
  code,
  installationId,
  onBound,
  onBack,
}: {
  code?: string;
  installationId?: string;
  onBound: (workspaceId: string) => void;
  onBack: () => void;
}) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  const started = useRef(false);
  const verify = useMutation({
    mutationFn: async (code: string) => {
      const { data } = await api.POST("/api/github/oauth", { body: { code } });
      if (data === undefined) {
        throw new Error("empty github oauth response");
      }
      return data;
    },
  });
  const install = useMutation({
    mutationFn: async (installationId: number) => {
      const { data } = await api.POST("/api/github/installations", { body: { installationId } });
      if (data === undefined) {
        throw new Error("empty github installation response");
      }
      return data;
    },
    onSuccess: async ({ workspaceId }) => {
      await queryClient.invalidateQueries({ queryKey: ["github", workspaceId] });
      onBound(workspaceId);
    },
  });
  const { mutate: verifyCode } = verify;
  useEffect(() => {
    // code は 1 回しか使えないので、StrictMode の二重実行でも 1 回だけ送る
    if (code === undefined || started.current) {
      return;
    }
    started.current = true;
    verifyCode(code);
  }, [code, verifyCode]);

  const back = (
    <Button variant="secondary" onClick={onBack}>
      ワークスペースへ戻る
    </Button>
  );
  let body;
  if (code === undefined) {
    body = <EmptyState icon={icon} title={noIntent} action={back} />;
  } else if (verify.isError) {
    body = <EmptyState icon={icon} title={verifyFailedMessage(verify.error)} action={back} />;
  } else if (verify.data === undefined) {
    body = (
      <div className="flex justify-center p-6 text-ink-sub">
        <Spinner />
      </div>
    );
  } else if (verify.data.candidates.length === 0) {
    body = (
      <EmptyState
        icon={icon}
        title="つなげるインストールがありません。組織の承認待ちなら、承認の後に『インストール済みのアカウントをつなぐ』からやり直してください"
        action={back}
      />
    );
  } else {
    const candidates = orderCandidates(verify.data.candidates, installationId);
    body = (
      <>
        <CandidatesHeading workspaceId={verify.data.workspaceId} />
        {install.isError && (
          <p role="alert" className="m-0 text-ui text-danger-ink">
            {installFailedMessage(install.error)}
          </p>
        )}
        <ul aria-label="つなげるインストール" className="m-0 flex list-none flex-col gap-2 p-0">
          {candidates.map((c) => {
            const emphasized = bindable(c) && String(c.id) === installationId;
            return (
              <li
                key={c.id}
                className={cx(
                  "flex flex-wrap items-center gap-3 rounded-card border px-3.5 py-3",
                  emphasized ? "border-accent bg-accent-soft" : "border-line bg-surface",
                )}
              >
                <div className="flex min-w-0 flex-1 flex-col gap-0.5">
                  <span className="truncate font-semibold">{c.account}</span>
                  <span className="text-xs text-ink-sub">
                    {accountTypeLabels[c.accountType]}
                    {c.boundHere && " ・ このワークスペースにつながっています"}
                    {c.boundElsewhere && " ・ ほかのワークスペースにつながっています"}
                  </span>
                </div>
                <Button
                  variant={emphasized ? "primary" : "secondary"}
                  size="sm"
                  disabled={!bindable(c) || install.isPending}
                  loading={install.isPending && install.variables === c.id}
                  onClick={() => install.mutate(c.id)}
                >
                  つなぐ
                </Button>
              </li>
            );
          })}
        </ul>
        {/* どれもつなげない・つなぐのに失敗したときにも、ここから戻れるようにする */}
        <div>{back}</div>
      </>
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
