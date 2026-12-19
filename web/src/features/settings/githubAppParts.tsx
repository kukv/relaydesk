import { GitBranch } from "lucide-react";
import { useEffect, useRef, useState, type FormEvent, type ReactNode, type RefObject } from "react";
import type { components } from "../../api/schema.gen";
import { showNotice } from "../../app/notice";
import { Button, ButtonLink } from "../../ui/Button";
import { Dialog } from "../../ui/Dialog";
import { EmptyState } from "../../ui/EmptyState";
import { FileField } from "../../ui/FileField";
import { SegmentedControl } from "../../ui/SegmentedControl";
import { RowItem, RowList } from "../../ui/Settings";
import { TextField } from "../../ui/TextField";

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

/**
 * App があるときの管理者の操作: 「組織に入れる」(GitHub の画面へのリンク)、「鍵を入れ替える」(ダイアログで .pem を選ぶ)、
 * 「登録を消す」(確認してから)。onRotate は入れ替え終えたら onRotated を呼ぶ(ダイアログを閉じる)。
 */
export function AppActions({
  app,
  confirmTitle,
  confirmTexts,
  deleting,
  onDelete,
  rotating,
  onRotate,
}: {
  app: GitHubApp;
  confirmTitle: string;
  // 確認の文。1 つずつ段落にする
  confirmTexts: string[];
  deleting: boolean;
  onDelete: (onDeleted: () => void) => void;
  rotating: boolean;
  onRotate: (privateKey: string, onRotated: () => void) => void;
}) {
  const [confirming, setConfirming] = useState(false);
  const [rotateOpen, setRotateOpen] = useState(false);
  return (
    <div className="flex flex-wrap items-center gap-2">
      <ButtonLink variant="secondary" href={app.installUrl} target="_blank" rel="noreferrer">
        組織に入れる
      </ButtonLink>
      <Button variant="secondary" onClick={() => setRotateOpen(true)}>
        鍵を入れ替える
      </Button>
      <Button variant="secondary" onClick={() => setConfirming(true)}>
        登録を消す
      </Button>
      <RotateKeyDialog
        app={app}
        open={rotateOpen}
        onOpenChange={setRotateOpen}
        rotating={rotating}
        onRotate={onRotate}
      />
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

/**
 * GitHub の App の設定の画面。持ち主が組織なら /organizations/<組織>/settings/apps/<slug>、個人なら /settings/apps/<slug>。
 * GitHub Enterprise でも開けるよう、origin は App の URL のものを使う。
 */
export function appSettingsUrl(app: GitHubApp): string {
  const { origin } = new URL(app.url);
  return app.ownerType === "Organization"
    ? `${origin}/organizations/${app.owner}/settings/apps/${app.slug}`
    : `${origin}/settings/apps/${app.slug}`;
}

type SetupMode = "create" | "existing";

/** App が無いときの管理者のフォーム: 「新しく作る」と「既存の App を使う」を切り替える。既定は新しく作る。 */
export function AppSetupChoice({ create, existing }: { create: ReactNode; existing: ReactNode }) {
  const [mode, setMode] = useState<SetupMode>("create");
  return (
    <div className="flex flex-col gap-4">
      {/* 切り替えの溝が横に伸びないよう、包んで中身の幅にする */}
      <div>
        <SegmentedControl
          label="App の用意のしかた"
          items={[
            { value: "create", label: "新しく作る" },
            { value: "existing", label: "既存の App を使う" },
          ]}
          value={mode}
          onChange={(v) => setMode(v as SetupMode)}
        />
      </div>
      {mode === "create" ? create : existing}
    </div>
  );
}

export type ExistingAppInput = components["schemas"]["GitHubExistingAppInput"];

// App ID は正の整数(先頭の 0 は受けない)。判定の正本はサーバで、ここはボタンの活性だけ
const appIdPattern = /^[1-9]\d*$/;

/**
 * 選んだ秘密鍵のファイルを、選んだときに文字列として読む(送るときに待たないので、続けて押しても 1 回だけ送る)。
 * 読めなければ知らせる。続けて別のファイルを選んだら、前の読み終わりは捨てる。reset で選んだものを忘れる。
 */
function usePrivateKeyFile() {
  const [text, setText] = useState<string>();
  const [reading, setReading] = useState(false);
  const latest = useRef<File | undefined>(undefined);
  const choose = (file: File | undefined) => {
    latest.current = file;
    setText(undefined);
    setReading(file !== undefined);
    if (file === undefined) return;
    file.text().then(
      (read) => {
        if (latest.current !== file) return;
        setText(read);
        setReading(false);
      },
      () => {
        if (latest.current !== file) return;
        setReading(false);
        showNotice("ファイルを読めませんでした");
      },
    );
  };
  const reset = () => choose(undefined);
  return { text, reading, choose, reset };
}

/**
 * 既存の App の登録: App ID と秘密鍵(.pem のファイル。ブラウザで文字列として読む)を入れる。
 * notes は登録の前に知っておくこと(Webhook の書き換え・要る権限など)。1 つずつ箇条にする。
 */
export function ExistingAppForm({
  notes,
  pending,
  onSubmit,
}: {
  notes: string[];
  pending: boolean;
  onSubmit: (input: ExistingAppInput) => void;
}) {
  const [appId, setAppId] = useState("");
  const key = usePrivateKeyFile();
  const id = appId.trim();
  const validId = appIdPattern.test(id);
  const ready = validId && key.text !== undefined;

  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!ready || pending || key.text === undefined) return;
    onSubmit({ appId: Number(id), privateKey: key.text });
  };

  return (
    <form onSubmit={submit} className="flex max-w-md flex-col gap-3">
      <TextField
        label="App ID"
        value={appId}
        onChange={(e) => setAppId(e.target.value)}
        inputMode="numeric"
        placeholder="123456"
        hint="GitHub の App の設定(General)にある App ID"
        error={id !== "" && !validId ? "正の整数で入力してください" : undefined}
        autoComplete="off"
      />
      <FileField label="秘密鍵" accept=".pem" onChange={(e) => key.choose(e.target.files?.[0])} />
      <ul className="m-0 flex list-disc flex-col gap-1 pl-5 text-xs text-ink-sub">
        {notes.map((note) => (
          <li key={note}>{note}</li>
        ))}
      </ul>
      <Button
        type="submit"
        variant="primary"
        loading={pending || key.reading}
        disabled={!ready}
        className="self-start"
      >
        登録する
      </Button>
    </form>
  );
}

/**
 * 秘密鍵の入れ替えのダイアログ: 鍵の作り方を案内し、.pem のファイルを選ばせる。
 * 閉じたら選んだファイルを忘れる(中身も閉じると消えるので、開き直すと空の欄になる)。失敗しても閉じない。
 * onRotate は入れ替え終えたら onRotated を呼ぶ(ダイアログを閉じる)。
 */
export function RotateKeyDialog({
  app,
  open,
  onOpenChange,
  rotating,
  onRotate,
}: {
  app: GitHubApp;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  rotating: boolean;
  onRotate: (privateKey: string, onRotated: () => void) => void;
}) {
  const key = usePrivateKeyFile();
  // 閉じ方(取り消し・Esc・成功)によらず、閉じたらファイルを忘れる
  const close = () => {
    key.reset();
    onOpenChange(false);
  };
  const rotate = () => {
    if (key.text === undefined || rotating) return;
    onRotate(key.text, close);
  };
  return (
    <Dialog
      open={open}
      onOpenChange={(next) => (next ? onOpenChange(true) : close())}
      title="秘密鍵を入れ替える"
      footer={
        <>
          <Button variant="secondary" onClick={close}>
            キャンセル
          </Button>
          <Button
            variant="primary"
            loading={rotating || key.reading}
            disabled={key.text === undefined}
            onClick={rotate}
          >
            入れ替える
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-3">
        <p className="m-0">
          GitHub の App の設定の「Private keys」で「Generate a private key」を押し、ダウンロードした .pem
          のファイルを選んでください。古い鍵は、入れ替えた後に GitHub で消します。
        </p>
        <a href={appSettingsUrl(app)} target="_blank" rel="noreferrer" className="self-start text-accent underline">
          App の設定を開く
        </a>
        <FileField label="秘密鍵" accept=".pem" onChange={(e) => key.choose(e.target.files?.[0])} />
      </div>
    </Dialog>
  );
}

/** 鍵を入れ替えた後の案内: GitHub に残った古い鍵を消してもらう。 */
export function RotatedKeyNote({ app }: { app: GitHubApp }) {
  return (
    <div className="flex flex-wrap items-center gap-2">
      <p className="m-0 text-sm">鍵を入れ替えました。GitHub の App の設定で、古い鍵を消してください。</p>
      <ButtonLink variant="secondary" size="sm" href={appSettingsUrl(app)} target="_blank" rel="noreferrer">
        App の設定を開く
      </ButtonLink>
    </div>
  );
}
