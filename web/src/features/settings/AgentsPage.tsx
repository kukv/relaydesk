import { Bot, Pencil, Plus, Trash2 } from "lucide-react";
import { useId, useState, type FormEvent } from "react";
import type { components } from "../../api/schema.gen";
import { Avatar } from "../../ui/Avatar";
import { Button } from "../../ui/Button";
import { cx } from "../../ui/cx";
import { Dialog } from "../../ui/Dialog";
import { EmptyState } from "../../ui/EmptyState";
import { ErrorState } from "../../ui/ErrorState";
import { IconButton } from "../../ui/IconButton";
import { Select } from "../../ui/Select";
import { RowItem, RowList, SettingsSection } from "../../ui/Settings";
import { Spinner } from "../../ui/Spinner";
import { TextArea } from "../../ui/TextArea";
import { TextField } from "../../ui/TextField";
import { efforts, models } from "../task/agentOptions";
import { AutoReviewSection } from "./AutoReviewSection";
import {
  useAgents,
  useAgentSettings,
  useCreateAgent,
  useDeleteAgent,
  useUpdateAgent,
  useUpdateAgentSettings,
} from "./useSettings";

type Agent = components["schemas"]["Agent"];
type AgentModel = components["schemas"]["AgentModel"];
type AgentEffort = components["schemas"]["AgentEffort"];

const modelOptions = models.map((m) => ({ value: m, label: m }));
const effortOptions = efforts.map((e) => ({ value: e, label: e }));

const touch = "max-[839px]:size-11";

type Editing = { kind: "new" } | { kind: "edit"; agent: Agent };

/**
 * エージェント: 一覧と、管理者の作成・編集・削除。
 * embedded は設定の枠の中に出すとき(余白は枠が持ち、見出しは節の h2)。
 */
export function AgentsPage({
  workspaceId,
  embedded = false,
  onNavigate,
}: {
  workspaceId: string;
  embedded?: boolean;
  onNavigate?: (href: string) => void;
}) {
  const agents = useAgents(workspaceId);
  const create = useCreateAgent(workspaceId);
  const update = useUpdateAgent(workspaceId);
  const remove = useDeleteAgent(workspaceId);
  const [editing, setEditing] = useState<Editing | null>(null);
  const [deleting, setDeleting] = useState<Agent | null>(null);
  const frame = cx("flex flex-col gap-4", !embedded && "p-4 min-[840px]:p-6");
  const heading = embedded ? (
    <h2 className="m-0 text-base font-semibold">エージェント</h2>
  ) : (
    <h1 className="m-0 text-lg font-semibold">エージェント</h1>
  );

  if (agents.isError && agents.data === undefined) {
    return (
      <div className={frame}>
        {heading}
        <ErrorState
          message="エージェントを読み込めませんでした"
          onRetry={() => void agents.refetch()}
          retrying={agents.isFetching}
        />
      </div>
    );
  }
  if (agents.data === undefined) {
    return (
      <div className={frame}>
        {heading}
        <div className="flex justify-center p-6 text-ink-sub">
          <Spinner />
        </div>
      </div>
    );
  }
  const { enabled, canManage } = agents.data;
  const icon = <Bot aria-hidden="true" className="size-7" strokeWidth={1.6} />;
  if (!enabled) {
    return (
      <div className={frame}>
        {heading}
        <EmptyState
          icon={icon}
          title="Anthropic の Workload Identity Federation(ANTHROPIC_FEDERATION_RULE_ID と ANTHROPIC_ORGANIZATION_ID)が設定されていないため、エージェントを使えません"
        />
      </div>
    );
  }

  return (
    <div className={frame}>
      {heading}
      <SettingsSection
        title="エージェントの一覧"
        description="タスクを任せたり、確認を求めたりできます"
        action={
          canManage && (
            <Button variant="secondary" size="sm" onClick={() => setEditing({ kind: "new" })}>
              <Plus aria-hidden="true" className="size-3.5" strokeWidth={2} />
              エージェントを作る
            </Button>
          )
        }
      >
        {agents.data.agents.length === 0 ? (
          <EmptyState icon={icon} title="エージェントはまだありません" />
        ) : (
          <RowList label="エージェントの一覧">
            {agents.data.agents.map((a) => (
              <RowItem key={a.id}>
                <Avatar kind="agent" name={a.displayName} />
                <div className="flex min-w-0 flex-1 flex-col">
                  <span className="truncate font-semibold">{a.displayName}</span>
                  <span className="truncate text-xs text-ink-sub">@{a.name}</span>
                </div>
                <span className="text-xs text-ink-sub">{a.model} · {a.effort}</span>
                {canManage && (
                  <>
                    <IconButton
                      size="sm"
                      className={touch}
                      label={`${a.displayName}を編集`}
                      icon={<Pencil aria-hidden="true" className="size-4" strokeWidth={2} />}
                      onClick={() => setEditing({ kind: "edit", agent: a })}
                    />
                    <IconButton
                      size="sm"
                      className={touch}
                      label={`${a.displayName}を削除`}
                      icon={<Trash2 aria-hidden="true" className="size-4" strokeWidth={2} />}
                      onClick={() => setDeleting(a)}
                    />
                  </>
                )}
              </RowItem>
            ))}
          </RowList>
        )}
      </SettingsSection>
      <RunLimitsSection workspaceId={workspaceId} />
      <AutoReviewSection workspaceId={workspaceId} onNavigate={onNavigate} />
      <AgentDialog
        editing={editing}
        pending={create.isPending || update.isPending}
        onClose={() => setEditing(null)}
        onCreate={(body) => create.mutate(body, { onSuccess: () => setEditing(null) })}
        onUpdate={(agentId, body) => update.mutate({ agentId, body }, { onSuccess: () => setEditing(null) })}
      />
      <Dialog
        open={deleting !== null}
        onOpenChange={(open) => !open && setDeleting(null)}
        title="エージェントを削除しますか"
        footer={
          <>
            <Button variant="secondary" onClick={() => setDeleting(null)}>
              キャンセル
            </Button>
            <Button
              variant="danger"
              loading={remove.isPending}
              onClick={() => deleting && remove.mutate(deleting.id, { onSettled: () => setDeleting(null) })}
            >
              削除する
            </Button>
          </>
        }
      >
        <p className="m-0">
          {deleting?.displayName}(@{deleting?.name})を削除します。プロジェクトの参加者からも外れます。担当や履歴には残ります
        </p>
      </Dialog>
    </div>
  );
}

/** 設定の欄ごとの名前と範囲。範囲はサーバが正本で、ここは保存ボタンの活性だけ。 */
const limitFields = [
  { key: "runTokenLimit", label: "run ごとのトークンの上限", min: 100_000, max: 100_000_000, unit: "トークン" },
  { key: "maxConcurrentRuns", label: "同時に動かす run の数", min: 1, max: 4, unit: "件" },
  { key: "monthlyTokenBudget", label: "月のトークンの予算", min: 1_000_000, max: 10_000_000_000, unit: "トークン" },
] as const;

type LimitKey = (typeof limitFields)[number]["key"];

const num = (n: number) => n.toLocaleString("ja-JP");

/**
 * run の上限と予算(run ごとのトークンの上限・ワークスペースで同時に動かす run の数・月のトークンの予算)と今月の使用量。
 * 管理者は変えられ、そうでなければ読むだけ。
 */
function RunLimitsSection({ workspaceId }: { workspaceId: string }) {
  const settings = useAgentSettings(workspaceId);
  const update = useUpdateAgentSettings(workspaceId);
  const [draft, setDraft] = useState<Partial<Record<LimitKey, string>>>({});
  if (settings.data === undefined) return null;
  const { canManage, monthlyTokenUsage, monthlyTokenBudget } = settings.data;
  const title = "run の上限と予算";
  const description =
    "トークンは重み付きの合計で数えます。同時に動かせない run は待機のまま順番を待ち、今月の予算を使い切ると run を止めます";
  const usage = (
    <p className="m-0 text-ui text-ink-sub">
      {`今月の使用量: ${num(monthlyTokenUsage)} / ${num(monthlyTokenBudget)} トークン(UTC の暦月)`}
    </p>
  );
  if (!canManage) {
    return (
      <SettingsSection title={title} description={description}>
        <dl className="m-0 flex flex-col gap-2">
          {limitFields.map((f) => (
            <div key={f.key} className="flex flex-wrap gap-x-3">
              <dt className="text-ui text-ink-sub">{f.label}</dt>
              <dd className="m-0 text-ui">{`${num(settings.data[f.key])} ${f.unit}`}</dd>
            </div>
          ))}
        </dl>
        {usage}
      </SettingsSection>
    );
  }
  const current = settings.data;
  const values = Object.fromEntries(
    limitFields.map((f) => {
      const text = (draft[f.key] ?? String(current[f.key])).trim();
      return [f.key, /^\d+$/.test(text) ? Number(text) : NaN];
    }),
  ) as Record<LimitKey, number>;
  const valid = limitFields.every((f) => values[f.key] >= f.min && values[f.key] <= f.max);
  const changed = limitFields.some((f) => values[f.key] !== current[f.key]);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (valid && changed) update.mutate(values, { onSuccess: () => setDraft({}) });
  };
  return (
    <SettingsSection title={title} description={description}>
      {/* 欄の下に hint・error が出ても、ボタンは入力欄の高さに揃える(mt-5 = 欄のラベルの高さ 16px + 間隔 4px) */}
      <form onSubmit={submit} className="flex flex-wrap items-start gap-2">
        {limitFields.map((f) => {
          const range = `${num(f.min)}〜${num(f.max)}`;
          const ok = values[f.key] >= f.min && values[f.key] <= f.max;
          return (
            <TextField
              key={f.key}
              label={f.label}
              hint={range}
              error={ok ? undefined : `${range} の整数で入力してください`}
              inputMode="numeric"
              value={draft[f.key] ?? String(current[f.key])}
              onChange={(e) => setDraft((d) => ({ ...d, [f.key]: e.target.value }))}
              autoComplete="off"
            />
          );
        })}
        <Button type="submit" variant="primary" className="mt-5" loading={update.isPending} disabled={!valid || !changed}>
          保存
        </Button>
      </form>
      {usage}
    </SettingsSection>
  );
}

function AgentDialog({
  editing,
  pending,
  onClose,
  onCreate,
  onUpdate,
}: {
  editing: Editing | null;
  pending: boolean;
  onClose: () => void;
  onCreate: (body: components["schemas"]["AgentCreate"]) => void;
  onUpdate: (agentId: string, body: components["schemas"]["AgentUpdate"]) => void;
}) {
  const formId = useId();
  const isNew = editing?.kind === "new";
  return (
    <Dialog
      open={editing !== null}
      onOpenChange={(open) => !open && onClose()}
      title={isNew ? "エージェントを作る" : "エージェントを編集"}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            キャンセル
          </Button>
          <Button type="submit" form={formId} variant="primary" loading={pending}>
            {isNew ? "作る" : "保存"}
          </Button>
        </>
      }
    >
      {/* 閉じたら中身ごと消えるので、開くたびに入力が初期値に戻る */}
      {editing !== null && (
        <AgentForm
          formId={formId}
          agent={editing.kind === "edit" ? editing.agent : undefined}
          onCreate={onCreate}
          onUpdate={onUpdate}
        />
      )}
    </Dialog>
  );
}

function AgentForm({
  formId,
  agent,
  onCreate,
  onUpdate,
}: {
  formId: string;
  agent: Agent | undefined;
  onCreate: (body: components["schemas"]["AgentCreate"]) => void;
  onUpdate: (agentId: string, body: components["schemas"]["AgentUpdate"]) => void;
}) {
  const [name, setName] = useState("");
  const [displayName, setDisplayName] = useState(agent?.displayName ?? "");
  const [model, setModel] = useState<AgentModel>(agent?.model ?? "claude-opus-5-5");
  const [effort, setEffort] = useState<AgentEffort>(agent?.effort ?? "high");
  const [instructions, setInstructions] = useState(agent?.instructions ?? "");
  const ready = displayName.trim() !== "" && (agent !== undefined || name.trim() !== "");

  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!ready) return;
    const body = { displayName: displayName.trim(), model, effort, instructions };
    if (agent === undefined) {
      onCreate({ ...body, name: name.trim() });
    } else {
      onUpdate(agent.id, body);
    }
  };

  return (
    <form id={formId} onSubmit={submit} className="flex flex-col gap-3">
      {agent === undefined && (
        <TextField
          label="名前"
          hint="メンションに使います。英小文字・数字・ハイフンの 1〜32 文字"
          value={name}
          onChange={(e) => setName(e.target.value)}
          placeholder="coder"
          autoComplete="off"
        />
      )}
      <TextField
        label="表示名"
        value={displayName}
        onChange={(e) => setDisplayName(e.target.value)}
        autoComplete="off"
      />
      <Select label="モデル" value={model} onValueChange={(v) => setModel(v as AgentModel)} options={modelOptions} />
      <Select label="effort" value={effort} onValueChange={(v) => setEffort(v as AgentEffort)} options={effortOptions} />
      <TextArea label="指示文" value={instructions} onChange={(e) => setInstructions(e.target.value)} />
    </form>
  );
}
