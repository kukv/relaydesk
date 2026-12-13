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

const models: AgentModel[] = ["claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5", "claude-fable-5-2"];
const modelOptions = models.map((m) => ({ value: m, label: m }));

const touch = "max-[839px]:size-11";

type Editing = { kind: "new" } | { kind: "edit"; agent: Agent };

/**
 * エージェント: 一覧と、管理者の作成・編集・削除。API キーは入力するだけで、返らず、欄にも入れない。
 * embedded は設定の枠の中に出すとき(余白は枠が持ち、見出しは節の h2)。
 */
export function AgentsPage({ workspaceId, embedded = false }: { workspaceId: string; embedded?: boolean }) {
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
          title="暗号化の鍵(SECRET_ENCRYPTION_KEY)が設定されていないため、エージェントを使えません"
        />
      </div>
    );
  }

  return (
    <div className={frame}>
      {heading}
      <SettingsSection
        title="エージェントの一覧"
        description="タスクを任せたり、確認を求めたりできます。API キーは保存するだけで、画面には出しません"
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
                <span className="text-xs text-ink-sub">{a.model}</span>
                <span className="text-xs text-ink-sub">API キー: {a.keyConfigured ? "設定済み" : "未設定"}</span>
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
      <TokenLimitSection workspaceId={workspaceId} />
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

const minTokenLimit = 100_000;
const maxTokenLimit = 100_000_000;

/** run ごとのトークンの上限。管理者は変えられ、そうでなければ読むだけ。範囲はサーバが正本で、ここは保存ボタンの活性だけ。 */
function TokenLimitSection({ workspaceId }: { workspaceId: string }) {
  const settings = useAgentSettings(workspaceId);
  const update = useUpdateAgentSettings(workspaceId);
  const [draft, setDraft] = useState<string | null>(null);
  if (settings.data === undefined) return null;
  const { runTokenLimit, canManage } = settings.data;
  const description = "1 回の run が使えるトークンの上限です(重み付きの合計)";
  if (!canManage) {
    return (
      <SettingsSection title="run ごとのトークンの上限" description={description}>
        <p className="m-0 text-ui">{`${runTokenLimit.toLocaleString("ja-JP")} トークン`}</p>
      </SettingsSection>
    );
  }
  const text = draft ?? String(runTokenLimit);
  const value = /^\d+$/.test(text.trim()) ? Number(text.trim()) : NaN;
  const valid = value >= minTokenLimit && value <= maxTokenLimit;
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (valid && value !== runTokenLimit) update.mutate(value, { onSuccess: () => setDraft(null) });
  };
  return (
    <SettingsSection title="run ごとのトークンの上限" description={description}>
      <form onSubmit={submit} className="flex flex-wrap items-end gap-2">
        <TextField
          label="run ごとのトークンの上限"
          hint={`${minTokenLimit.toLocaleString("ja-JP")}〜${maxTokenLimit.toLocaleString("ja-JP")}`}
          error={valid ? undefined : `${minTokenLimit.toLocaleString("ja-JP")}〜${maxTokenLimit.toLocaleString("ja-JP")} の整数で入力してください`}
          inputMode="numeric"
          value={text}
          onChange={(e) => setDraft(e.target.value)}
          autoComplete="off"
        />
        <Button type="submit" variant="primary" loading={update.isPending} disabled={!valid || value === runTokenLimit}>
          保存
        </Button>
      </form>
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
  const [instructions, setInstructions] = useState(agent?.instructions ?? "");
  const [apiKey, setApiKey] = useState("");
  const key = apiKey.trim();
  const ready = displayName.trim() !== "" && (agent !== undefined || (name.trim() !== "" && key !== ""));

  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!ready) return;
    const body = { displayName: displayName.trim(), model, instructions };
    if (agent === undefined) {
      onCreate({ ...body, name: name.trim(), apiKey: key });
    } else {
      // キーの欄が空なら変えない
      onUpdate(agent.id, key === "" ? body : { ...body, apiKey: key });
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
      <TextArea label="指示文" value={instructions} onChange={(e) => setInstructions(e.target.value)} />
      <TextField
        label="API キー"
        type="password"
        hint={agent === undefined ? "Anthropic の API キー。保存するだけで、画面には出しません" : "変えるときだけ入力"}
        value={apiKey}
        onChange={(e) => setApiKey(e.target.value)}
        autoComplete="off"
      />
    </form>
  );
}
