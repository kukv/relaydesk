import { GitBranch } from "lucide-react";
import { useEffect, useRef, useState, type RefObject } from "react";
import type { components } from "../../api/schema.gen";
import { Button, ButtonLink } from "../../ui/Button";
import { Dialog } from "../../ui/Dialog";
import { EmptyState } from "../../ui/EmptyState";
import { RowItem, RowList } from "../../ui/Settings";

// 実装用の App(GithubSection)とレビュー用の App(ReviewerAppSection)の節で同じもの

export type GitHubApp = components["schemas"]["GitHubApp"];
type GitHubInstallation = components["schemas"]["GitHubInstallation"];
export type SubmitManifest = (url: string, manifest: string) => void;

/** GitHub のアカウントの種類の表示。 */
export const accountTypeLabels = { User: "個人", Organization: "組織" } as const;

/** GitHub の App の名前の上限。 */
export const maxAppNameLength = 34;

/** 名前が上限を超えるか。サーバと同じく前後の空白を除き、文字(コードポイント)で数える。 */
export function isAppNameTooLong(name: string): boolean {
  return [...name.trim()].length > maxAppNameLength;
}

export const githubIcon = <GitBranch aria-hidden="true" className="size-7" strokeWidth={1.6} />;

/**
 * App の登録を消した後に、フォーカスを節の見出しへ移す(「登録を消す」のボタンが無くなるため)。
 * AppActions は消えるので、App が無くなっても残る部品で呼ぶ。消し終えたら markDeleted を呼ぶ。
 * 消すと節ごと無くなることがあるなら、そのときの行き先の見出しを fallbackRef で渡す。
 */
export function useFocusAfterDelete(app: GitHubApp | undefined, fallbackRef?: RefObject<HTMLHeadingElement | null>) {
  const headingRef = useRef<HTMLHeadingElement>(null);
  // 消し終えた回数と、そのうち見出しへ移し終えた回数
  const [deleted, setDeleted] = useState(0);
  const focusedFor = useRef(0);
  // 取り直した連携に App が無くなって(ダイアログも閉じて)から移す。開いたダイアログはフォーカスを中に留める
  useEffect(() => {
    if (deleted === focusedFor.current || app !== undefined) return;
    focusedFor.current = deleted;
    (headingRef.current ?? fallbackRef?.current)?.focus();
  }, [deleted, app, fallbackRef]);
  return { headingRef, markDeleted: () => setDeleted((n) => n + 1) };
}

/** App の名前(GitHub の App の画面へのリンク)。 */
export function AppLink({ app }: { app: GitHubApp }) {
  return (
    <a href={app.url} target="_blank" rel="noreferrer" className="truncate font-semibold text-accent underline">
      {app.name}
    </a>
  );
}

/** App のインストール先の一覧。 */
export function InstallationList({ label, installations }: { label: string; installations: GitHubInstallation[] }) {
  if (installations.length === 0) return <EmptyState icon={githubIcon} title="まだインストールされていません" />;
  return (
    <RowList label={label}>
      {installations.map((i) => (
        <RowItem key={i.id}>
          <span className="min-w-0 flex-1 truncate font-semibold">{i.account}</span>
          <span className="text-xs text-ink-sub">{accountTypeLabels[i.accountType]}</span>
        </RowItem>
      ))}
    </RowList>
  );
}

/** App があるときの管理者の操作: 「組織に入れる」(GitHub の画面へのリンク)と「登録を消す」(確認してから)。 */
export function AppActions({
  app,
  confirmTitle,
  confirmTexts,
  deleting,
  onDelete,
}: {
  app: GitHubApp;
  confirmTitle: string;
  // 確認の文。1 つずつ段落にする
  confirmTexts: string[];
  deleting: boolean;
  onDelete: (onDeleted: () => void) => void;
}) {
  const [confirming, setConfirming] = useState(false);
  return (
    <div className="flex flex-wrap items-center gap-2">
      <ButtonLink variant="secondary" href={app.installUrl} target="_blank" rel="noreferrer">
        組織に入れる
      </ButtonLink>
      <Button variant="secondary" onClick={() => setConfirming(true)}>
        登録を消す
      </Button>
      <Dialog
        open={confirming}
        onOpenChange={setConfirming}
        title={confirmTitle}
        footer={
          <>
            <Button variant="secondary" onClick={() => setConfirming(false)}>
              キャンセル
            </Button>
            <Button
              variant="danger"
              loading={deleting}
              onClick={() => onDelete(() => setConfirming(false))}
            >
              登録を消す
            </Button>
          </>
        }
      >
        <div className="flex flex-col gap-2">
          {confirmTexts.map((text) => (
            <p key={text} className="m-0">
              {text}
            </p>
          ))}
        </div>
      </Dialog>
    </div>
  );
}
