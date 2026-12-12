import { useId, useState } from "react";
import { Button } from "../../ui/Button";
import { ErrorState } from "../../ui/ErrorState";
import { SettingsSection } from "../../ui/Settings";
import { Spinner } from "../../ui/Spinner";
import { TextArea } from "../../ui/TextArea";
import { TextField } from "../../ui/TextField";
import { useWorkspace } from "../workspace/useWorkspaces";
import { useUpdateWorkspace } from "./useSettings";

type Draft = Partial<Record<"name" | "description", string>>;

/** 一般: ワークスペースの名前と説明。admin だけが変えられる。PATCH は全置換なので両方を送る。 */
export function GeneralSection({ workspaceId, canEdit }: { workspaceId: string; canEdit: boolean }) {
  const query = useWorkspace(workspaceId);
  const update = useUpdateWorkspace(workspaceId);
  const formId = useId();
  // 触った項目だけを手元に持つ(取り直しで入力中の値を消さない)
  const [draft, setDraft] = useState<Draft>({});
  const workspace = query.data;
  if (workspace === undefined) {
    return (
      <SettingsSection title="一般">
        {query.isError ? (
          <ErrorState
            message="ワークスペースを読み込めませんでした"
            onRetry={() => void query.refetch()}
            retrying={query.isFetching}
          />
        ) : (
          <div className="flex justify-center p-6 text-ink-sub">
            <Spinner />
          </div>
        )}
      </SettingsSection>
    );
  }
  if (!canEdit) {
    return (
      <SettingsSection title="一般" description="名前と説明を変えられるのは管理者だけです">
        <dl className="m-0 flex flex-col gap-3 rounded-card border border-line bg-surface p-4">
          <div className="flex flex-col gap-1">
            <dt className="text-xs font-medium text-ink-sub">名前</dt>
            <dd className="m-0 text-ui">{workspace.name}</dd>
          </div>
          <div className="flex flex-col gap-1">
            <dt className="text-xs font-medium text-ink-sub">説明</dt>
            <dd className="m-0 whitespace-pre-wrap text-ui">{workspace.description || "なし"}</dd>
          </div>
        </dl>
      </SettingsSection>
    );
  }
  const name = draft.name ?? workspace.name;
  const description = draft.description ?? workspace.description;
  const dirty = Object.keys(draft).length > 0;
  const ready = dirty && name.trim() !== "";
  return (
    <SettingsSection title="一般">
      <form
        id={formId}
        className="flex flex-col gap-3 rounded-card border border-line bg-surface p-4"
        onSubmit={(e) => {
          e.preventDefault();
          if (!ready || update.isPending) return;
          update.mutate({ name: name.trim(), description }, { onSuccess: () => setDraft({}) });
        }}
      >
        <TextField
          label="名前"
          value={name}
          onChange={(e) => setDraft((d) => ({ ...d, name: e.target.value }))}
          required
        />
        <TextArea
          label="説明"
          rows={3}
          value={description}
          onChange={(e) => setDraft((d) => ({ ...d, description: e.target.value }))}
        />
        <div className="flex justify-end gap-2">
          {dirty && (
            <Button variant="secondary" onClick={() => setDraft({})}>
              元に戻す
            </Button>
          )}
          <Button variant="primary" type="submit" disabled={!ready} loading={update.isPending}>
            変更を保存
          </Button>
        </div>
      </form>
    </SettingsSection>
  );
}
