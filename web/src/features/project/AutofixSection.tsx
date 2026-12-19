import { TriangleAlert } from "lucide-react";
import { useState, type FormEvent } from "react";
import { Button } from "../../ui/Button";
import { ErrorState } from "../../ui/ErrorState";
import { Select, type SelectOption } from "../../ui/Select";
import { SettingsSection } from "../../ui/Settings";
import { Spinner } from "../../ui/Spinner";
import { Switch } from "../../ui/Switch";
import { useMentionCandidates } from "../task/mentions";
import { useAutofixSettings, useUpdateAutofixSettings, type AutofixWarning } from "./useAutofixSettings";
import { useWorkRepositories } from "./useWorkRepositories";

type Props = { workspaceId: string; projectId: string };

const title = "Renovate の CI 失敗を自動で直す";
const description =
  "作業するリポジトリで Renovate の PR の CI が落ちたら、タスクを作ってエージェントが直します。直せないときは連絡先の人に戻します。オンにすると、ワークスペースのサービスアカウント(表示名「自動化」)がこのプロジェクトの参加者になります";

const warningText: Record<AutofixWarning, string> = {
  agent_not_visible: "選んだエージェントがこのプロジェクトを見られません。エージェントを選び直してください",
  contact_cannot_write: "連絡先の人がこのプロジェクトのタスクを書けません。連絡先の人を選び直してください",
};

type Draft = Partial<{ enabled: boolean; workRepositoryId: string; agentId: string; contactUserId: string }>;

// 今の値が候補に無いときも、欄を空にしないよう、その値を名前の代わりの文で残す。候補が読み込み中・失敗なら
// その旨を、読み込めて見つからない(消えた・見られない)なら missing を出す
function withCurrent(
  options: SelectOption[],
  current: string | undefined,
  list: { data?: unknown; isError: boolean },
  missing: string,
): SelectOption[] {
  if (current === undefined || options.some((o) => o.value === current)) return options;
  const label = list.data === undefined ? (list.isError ? "名前を読み込めません" : "読み込み中") : missing;
  return [{ value: current, label }, ...options];
}

/**
 * 自動修正の設定: オン・オフと、直す作業リポジトリ・エージェント・連絡先の人。触った項目だけを手元に持ち、保存でまとめて送る。
 * エージェントと連絡先の候補はメンションの候補(プロジェクトを見られる相手。サービスアカウントはサーバが除く)から取り、
 * 使えるかの判定と警告はサーバに任せる。
 */
export function AutofixSection({ workspaceId, projectId }: Props) {
  const settings = useAutofixSettings(workspaceId, projectId);
  const repositories = useWorkRepositories(workspaceId, projectId);
  const candidates = useMentionCandidates(workspaceId, projectId);
  const update = useUpdateAutofixSettings(workspaceId, projectId);
  const [draft, setDraft] = useState<Draft>({});
  const set = (change: Draft) => setDraft((d) => ({ ...d, ...change }));

  if (settings.data === undefined) {
    return (
      <SettingsSection title={title} description={description}>
        {settings.isError ? (
          <ErrorState
            message="自動修正の設定を読み込めませんでした"
            onRetry={() => void settings.refetch()}
            retrying={settings.isFetching}
          />
        ) : (
          <div className="flex justify-center p-6 text-ink-sub">
            <Spinner />
          </div>
        )}
      </SettingsSection>
    );
  }
  const current = settings.data;
  const value = {
    enabled: draft.enabled ?? current.enabled,
    workRepositoryId: draft.workRepositoryId ?? current.workRepositoryId,
    agentId: draft.agentId ?? current.agentId,
    contactUserId: draft.contactUserId ?? current.contactUserId,
  };
  const members = candidates.data?.members ?? [];
  const repoOptions = withCurrent(
    (repositories.data ?? []).map((r) => ({ value: r.id, label: r.fullName })),
    value.workRepositoryId,
    repositories,
    "登録が見つからないリポジトリ",
  );
  const agentOptions = withCurrent(
    members.filter((m) => m.principal.kind === "agent").map((m) => ({ value: m.principal.id, label: m.displayName })),
    value.agentId,
    candidates,
    "見つからないエージェント",
  );
  // Viewer はタスクを書けないので候補に出さない(使い勝手のため。書けるかの正本はサーバの検証)
  const contactOptions = withCurrent(
    members
      .filter((m) => m.principal.kind === "user" && m.role !== "viewer")
      .map((m) => ({ value: m.principal.id, label: m.displayName })),
    value.contactUserId,
    candidates,
    "見つからない人",
  );
  const disabled = !current.canManage;
  const dirty = Object.keys(draft).length > 0;
  const complete =
    !value.enabled ||
    (value.workRepositoryId !== undefined && value.agentId !== undefined && value.contactUserId !== undefined);
  const ready = !disabled && dirty && complete;

  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!ready || update.isPending) return;
    // オフはほかの値を見ないので送らない(選んでいた値はサーバに残る)
    const body = value.enabled
      ? {
          enabled: true,
          workRepositoryId: value.workRepositoryId,
          agentId: value.agentId,
          contactUserId: value.contactUserId,
        }
      : { enabled: false };
    update.mutate(body, { onSuccess: () => setDraft({}) });
  };

  return (
    <SettingsSection title={title} description={description}>
      {current.warnings.length > 0 && (
        <ul className="m-0 flex list-none flex-col gap-1 p-0">
          {current.warnings.map((w) => (
            <li key={w} className="flex items-start gap-1.5 text-xs text-warning-ink">
              <TriangleAlert aria-hidden="true" className="mt-px size-3.5 shrink-0" strokeWidth={2} />
              {warningText[w]}
            </li>
          ))}
        </ul>
      )}
      <form
        className="flex flex-col gap-3 rounded-card border border-line bg-surface p-4"
        onSubmit={submit}
        aria-label={title}
      >
        <Switch
          label="自動で直す"
          checked={value.enabled}
          disabled={disabled}
          onCheckedChange={(enabled) => set({ enabled })}
        />
        <Select
          label="作業リポジトリ"
          hint={repositories.data?.length === 0 ? "先に作業するリポジトリを登録してください" : undefined}
          value={value.workRepositoryId}
          options={repoOptions}
          placeholder="選んでください"
          disabled={disabled || !value.enabled}
          onValueChange={(workRepositoryId) => set({ workRepositoryId })}
        />
        <Select
          label="直すエージェント"
          value={value.agentId}
          options={agentOptions}
          placeholder="選んでください"
          disabled={disabled || !value.enabled}
          onValueChange={(agentId) => set({ agentId })}
        />
        <Select
          label="連絡先の人"
          hint="直せないときに担当者にし、メンションで知らせます"
          value={value.contactUserId}
          options={contactOptions}
          placeholder="選んでください"
          disabled={disabled || !value.enabled}
          onValueChange={(contactUserId) => set({ contactUserId })}
        />
        {!disabled && (
          <div className="flex justify-end gap-2">
            {dirty && (
              <Button variant="secondary" onClick={() => setDraft({})}>
                元に戻す
              </Button>
            )}
            <Button variant="primary" type="submit" disabled={!ready} loading={update.isPending}>
              保存
            </Button>
          </div>
        )}
      </form>
    </SettingsSection>
  );
}
