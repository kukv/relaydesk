import { SortableContext, verticalListSortingStrategy } from "@dnd-kit/sortable";
import { Archive, Ellipsis, Plus, X } from "lucide-react";
import { useId, useRef, useState, type ReactNode } from "react";
import { Button } from "../../ui/Button";
import { Chip } from "../../ui/Chip";
import { Dialog } from "../../ui/Dialog";
import { ErrorState } from "../../ui/ErrorState";
import { IconButton } from "../../ui/IconButton";
import { Menu } from "../../ui/Menu";
import { Select } from "../../ui/Select";
import { RowList, SettingsSection } from "../../ui/Settings";
import { Spinner } from "../../ui/Spinner";
import { TextField } from "../../ui/TextField";
import { useCreateProjectProperty, type PropertyCreateInput } from "../project/useProject";
import { useProjectProperties } from "../tasks/useTasks";
import type { Property } from "../tasks/view";
import { COLOR_CHOICES, ColorChoices } from "./ColorChoices";
import { SortableArea, SortableRow } from "./Sortable";
import {
  dropOrder,
  propertyPatch,
  reorder,
  useCreateWorkspaceProperty,
  useReorderWorkspaceProperties,
  useReorderProjectProperties,
  useUpdateProjectOnlyProperty,
  useUpdateWorkspaceProperty,
  useWorkspaceProperties,
  type PropertyUpdate,
} from "./useSettings";

/** プロパティの型の表示名(親 §8 の 8 つ)。 */
export const propertyTypeLabels: Record<Property["type"], string> = {
  text: "テキスト",
  number: "数値",
  date: "日付",
  single_select: "単一選択",
  multi_select: "複数選択",
  person: "人",
  url: "URL",
  checkbox: "チェックボックス",
};

const isSelect = (type: Property["type"]) => type === "single_select" || type === "multi_select";

// 書き込みの口。種類ごとに別の mutation(定義の編集とアーカイブは同じ PATCH でも分ける)
type Write<V> = { mutate: (vars: V, opts?: { onSuccess?: () => void }) => void; isPending: boolean };
type Actions = {
  create: Write<PropertyCreateInput>;
  edit: Write<PropertyUpdate>;
  archive: Write<PropertyUpdate>;
  // 定義の並べ替え(共通の定義は共通どうし、専用の定義はそのプロジェクトの専用どうし)
  reorder: Write<string[]>;
};

/**
 * プロパティの定義の一覧と編集。projectId を渡すとプロジェクト専用の定義(プロジェクトの設定のタブ)、
 * 省くとワークスペース共通の定義(ワークスペースの設定)。canEdit は admin(共通)/ オーナー(専用)。
 */
export function PropertiesSection({
  workspaceId,
  projectId,
  canEdit,
}: {
  workspaceId: string;
  projectId?: string;
  canEdit: boolean;
}) {
  return projectId === undefined ? (
    <WorkspaceProperties workspaceId={workspaceId} canEdit={canEdit} />
  ) : (
    <ProjectOnlyProperties workspaceId={workspaceId} projectId={projectId} canEdit={canEdit} />
  );
}

function WorkspaceProperties({ workspaceId, canEdit }: { workspaceId: string; canEdit: boolean }) {
  const query = useWorkspaceProperties(workspaceId);
  const actions: Actions = {
    create: useCreateWorkspaceProperty(workspaceId),
    edit: useUpdateWorkspaceProperty(workspaceId, "プロパティを変更できませんでした"),
    archive: useUpdateWorkspaceProperty(workspaceId, "プロパティのアーカイブを変えられませんでした"),
    reorder: useReorderWorkspaceProperties(workspaceId),
  };
  return (
    <Definitions
      level={2}
      title="カスタムプロパティ"
      description="定義はワークスペースに置き、各プロジェクトで使うものを選びます。アーカイブしてもタスクの値は残ります"
      addLabel="プロパティを追加"
      properties={query.data}
      failed={query.isError && query.data === undefined}
      onRetry={() => void query.refetch()}
      retrying={query.isFetching}
      canEdit={canEdit}
      actions={actions}
    />
  );
}

function ProjectOnlyProperties({
  workspaceId,
  projectId,
  canEdit,
}: {
  workspaceId: string;
  projectId: string;
  canEdit: boolean;
}) {
  const query = useProjectProperties(workspaceId, projectId);
  const actions: Actions = {
    create: useCreateProjectProperty(workspaceId, projectId),
    edit: useUpdateProjectOnlyProperty(workspaceId, projectId, "プロパティを変更できませんでした"),
    archive: useUpdateProjectOnlyProperty(workspaceId, projectId, "プロパティのアーカイブを変えられませんでした"),
    reorder: useReorderProjectProperties(workspaceId, projectId),
  };
  return (
    <Definitions
      level={3}
      title="このプロジェクト専用のプロパティ"
      addLabel="専用のプロパティを追加"
      properties={query.data?.filter((p) => p.property.projectOnly).map((p) => p.property)}
      failed={query.isError && query.data === undefined}
      onRetry={() => void query.refetch()}
      retrying={query.isFetching}
      canEdit={canEdit}
      actions={actions}
    />
  );
}

// 見出し(h2 の節 / h3 の小見出し)と右の「追加」
function Frame({
  level,
  title,
  description,
  action,
  children,
}: {
  level: 2 | 3;
  title: string;
  description?: string;
  action: ReactNode;
  children: ReactNode;
}) {
  if (level === 2) {
    return (
      <SettingsSection title={title} description={description} action={action}>
        {children}
      </SettingsSection>
    );
  }
  return (
    <div className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="m-0 text-sm font-semibold">{title}</h3>
        {action}
      </div>
      {children}
    </div>
  );
}

function Definitions({
  level,
  title,
  description,
  addLabel,
  properties,
  failed,
  onRetry,
  retrying,
  canEdit,
  actions,
}: {
  level: 2 | 3;
  title: string;
  description?: string;
  addLabel: string;
  properties: Property[] | undefined;
  failed: boolean;
  onRetry: () => void;
  retrying: boolean;
  canEdit: boolean;
  actions: Actions;
}) {
  const [creating, setCreating] = useState(false);
  const [editing, setEditing] = useState<Property | null>(null);
  const action = canEdit && (
    <Button variant="secondary" size="sm" onClick={() => setCreating(true)}>
      <Plus aria-hidden="true" className="size-3.5" strokeWidth={2} />
      {addLabel}
    </Button>
  );
  let content: ReactNode;
  if (failed) {
    content = <ErrorState message="プロパティを読み込めませんでした" onRetry={onRetry} retrying={retrying} />;
  } else if (properties === undefined) {
    content = (
      <div className="flex justify-center p-6 text-ink-sub">
        <Spinner />
      </div>
    );
  } else if (properties.length === 0) {
    content = <p className="m-0 text-xs text-ink-sub">プロパティはまだありません</p>;
  } else {
    const { reorder: reorderWrite } = actions;
    const ids = properties.map((p) => p.id);
    // 送っている間もつまみは残す(キーボードのフォーカスを失わない)。その間のドロップは受けない
    const sortable = canEdit;
    content = (
      <SortableArea
        id="property-list"
        nameOf={(id) => properties.find((p) => p.id === id)?.name ?? ""}
        onDrop={(activeId, overId) => {
          const next = dropOrder(ids, activeId, overId);
          if (next !== null && !reorderWrite.isPending) reorderWrite.mutate(next);
        }}
      >
        <SortableContext items={ids} strategy={verticalListSortingStrategy}>
          <RowList label={title}>
            {properties.map((p) => (
              <SortableRow key={p.id} id={p.id} name={p.name} sortable={sortable}>
                <span className="min-w-0 flex-1 truncate">{p.name}</span>
                {p.archived && (
                  <Chip>
                    <Archive aria-hidden="true" className="size-3" strokeWidth={2} />
                    アーカイブ
                  </Chip>
                )}
                <span className="text-xs text-ink-sub">{propertyTypeLabels[p.type]}</span>
                {canEdit && (
                  <Menu
                    trigger={
                      <IconButton
                        size="sm"
                        label={`${p.name} のメニュー`}
                        icon={<Ellipsis aria-hidden="true" className="size-4" strokeWidth={2} />}
                      />
                    }
                    items={[
                      { label: "編集", onSelect: () => setEditing(p) },
                      {
                        label: p.archived ? "アーカイブから戻す" : "アーカイブ",
                        onSelect: () =>
                          actions.archive.mutate({ id: p.id, body: propertyPatch(p, { archived: !p.archived }) }),
                      },
                    ]}
                  />
                )}
              </SortableRow>
            ))}
          </RowList>
        </SortableContext>
      </SortableArea>
    );
  }
  return (
    <Frame level={level} title={title} description={description} action={action}>
      {content}
      {creating && <CreatePropertyDialog title={addLabel} create={actions.create} onClose={() => setCreating(false)} />}
      {editing !== null && (
        <EditPropertyDialog
          // 開き直したら下書きを捨てる
          key={editing.id}
          property={editing}
          edit={actions.edit}
          onClose={() => setEditing(null)}
        />
      )}
    </Frame>
  );
}

const typeOptions = (Object.keys(propertyTypeLabels) as Property["type"][]).map((value) => ({
  value,
  label: propertyTypeLabels[value],
}));

const nextColor = (count: number) => COLOR_CHOICES[count % COLOR_CHOICES.length].value;

// 選択肢の下書き。id は既存の選択肢(消せない。アーカイブだけ)、無ければ新しい選択肢
type OptionDraft = { key: string; id?: string; name: string; color: string; archived: boolean };

// 選択肢の欄(作成と編集で共通)。新しい選択肢だけ外せる。既存の選択肢はアーカイブする
function OptionsEditor({
  options,
  onChange,
  newKey,
}: {
  options: OptionDraft[];
  onChange: (options: OptionDraft[]) => void;
  newKey: () => string;
}) {
  const set = (key: string, change: Partial<OptionDraft>) =>
    onChange(options.map((o) => (o.key === key ? { ...o, ...change } : o)));
  const keys = options.map((o) => o.key);
  const label = (o: OptionDraft, i: number) => (o.name.trim() === "" ? `選択肢 ${i + 1}` : o.name);
  return (
    <div className="flex flex-col gap-2">
      <span className="text-xs font-medium text-ink">選択肢</span>
      {options.length > 0 && (
        <SortableArea
          id="option-list"
          nameOf={(key) => {
            const i = keys.indexOf(key);
            return i < 0 ? "" : label(options[i], i);
          }}
          onDrop={(activeId, overId) => {
            const from = keys.indexOf(activeId);
            const to = keys.indexOf(overId);
            if (from >= 0 && to >= 0 && from !== to) onChange(reorder(options, from, to));
          }}
        >
          <SortableContext items={keys} strategy={verticalListSortingStrategy}>
            <RowList label="選択肢">
              {options.map((o, i) => (
                <SortableRow key={o.key} id={o.key} name={label(o, i)} sortable>
                  <div className="flex min-w-0 flex-1 flex-col gap-1.5 py-1">
                    <div className="flex items-center gap-2">
                      <div className="min-w-0 flex-1">
                        <TextField
                          label={`選択肢 ${i + 1} の名前`}
                          hideLabel
                          placeholder={`選択肢 ${i + 1}`}
                          value={o.name}
                          onChange={(e) => set(o.key, { name: e.target.value })}
                        />
                      </div>
                      {o.archived && <Chip>アーカイブ</Chip>}
                      {o.id === undefined ? (
                        <IconButton
                          size="sm"
                          label={`選択肢 ${i + 1} を外す`}
                          onClick={() => onChange(options.filter((x) => x.key !== o.key))}
                          icon={<X aria-hidden="true" className="size-3.5" strokeWidth={2} />}
                        />
                      ) : (
                        <Button variant="ghost" size="sm" onClick={() => set(o.key, { archived: !o.archived })}>
                          {o.archived ? `${label(o, i)} を戻す` : `${label(o, i)} をアーカイブ`}
                        </Button>
                      )}
                    </div>
                    {!o.archived && (
                      <ColorChoices
                        label={`選択肢 ${i + 1} の色`}
                        value={o.color}
                        onChange={(color) => set(o.key, { color })}
                      />
                    )}
                  </div>
                </SortableRow>
              ))}
            </RowList>
          </SortableContext>
        </SortableArea>
      )}
      <div>
        <Button
          variant="ghost"
          size="sm"
          onClick={() =>
            onChange([...options, { key: newKey(), name: "", color: nextColor(options.length), archived: false }])
          }
        >
          <Plus aria-hidden="true" className="size-3.5" strokeWidth={2} />
          選択肢を追加
        </Button>
      </div>
    </div>
  );
}

// 新しい選択肢の React の key(イベントの中でだけ呼ぶ)
function useNewKey() {
  const n = useRef(0);
  return () => `new-${n.current++}`;
}

// プロパティを作る。単一選択・複数選択は選択肢(名前と色)を付けられる。名前の無い選択肢は送らない
function CreatePropertyDialog({
  title,
  create,
  onClose,
}: {
  title: string;
  create: Write<PropertyCreateInput>;
  onClose: () => void;
}) {
  const formId = useId();
  const newKey = useNewKey();
  const [name, setName] = useState("");
  const [type, setType] = useState<Property["type"]>("text");
  const [options, setOptions] = useState<OptionDraft[]>([]);
  const ready = name.trim() !== "";

  const submit = () => {
    const filled = options.filter((o) => o.name.trim() !== "").map((o) => ({ name: o.name.trim(), color: o.color }));
    create.mutate(
      { name: name.trim(), type, ...(isSelect(type) && filled.length > 0 ? { options: filled } : {}) },
      { onSuccess: onClose },
    );
  };

  return (
    <Dialog
      open
      onOpenChange={(open) => !open && onClose()}
      title={title}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            キャンセル
          </Button>
          <Button variant="primary" type="submit" form={formId} disabled={!ready} loading={create.isPending}>
            追加する
          </Button>
        </>
      }
    >
      <form
        id={formId}
        className="flex flex-col gap-3"
        onSubmit={(e) => {
          e.preventDefault();
          if (ready && !create.isPending) submit();
        }}
      >
        <TextField label="名前" value={name} onChange={(e) => setName(e.target.value)} required />
        <Select label="型" value={type} onValueChange={(v) => setType(v as Property["type"])} options={typeOptions} />
        {isSelect(type) && <OptionsEditor options={options} onChange={setOptions} newKey={newKey} />}
      </form>
    </Dialog>
  );
}

// 名前と選択肢(追加・並べ替え・名前と色・アーカイブ)を変える。型は変えられない。
// 選択肢は消せないので、既存の選択肢をすべて ID つきで送る
function EditPropertyDialog({
  property,
  edit,
  onClose,
}: {
  property: Property;
  edit: Write<PropertyUpdate>;
  onClose: () => void;
}) {
  const formId = useId();
  const newKey = useNewKey();
  const [name, setName] = useState(property.name);
  const [options, setOptions] = useState<OptionDraft[]>(() =>
    property.options.map((o) => ({ key: o.id, id: o.id, name: o.name, color: o.color, archived: o.archived })),
  );
  // 既存の選択肢は名前を空にできない(新しい選択肢は空なら送らない)
  const ready = name.trim() !== "" && options.every((o) => o.id === undefined || o.name.trim() !== "");

  const submit = () => {
    const sent = options
      .filter((o) => o.id !== undefined || o.name.trim() !== "")
      .map((o) => ({ ...(o.id !== undefined ? { id: o.id } : {}), name: o.name.trim(), color: o.color, archived: o.archived }));
    edit.mutate(
      { id: property.id, body: propertyPatch(property, { name: name.trim(), ...(isSelect(property.type) ? { options: sent } : {}) }) },
      { onSuccess: onClose },
    );
  };

  return (
    <Dialog
      open
      onOpenChange={(open) => !open && onClose()}
      title={`${property.name} を編集`}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            キャンセル
          </Button>
          <Button variant="primary" type="submit" form={formId} disabled={!ready} loading={edit.isPending}>
            保存
          </Button>
        </>
      }
    >
      <form
        id={formId}
        className="flex flex-col gap-3"
        onSubmit={(e) => {
          e.preventDefault();
          if (ready && !edit.isPending) submit();
        }}
      >
        <TextField label="名前" value={name} onChange={(e) => setName(e.target.value)} required />
        <p className="m-0 flex items-center gap-1.5 text-xs text-ink-sub">
          型: {propertyTypeLabels[property.type]}(作った後は変えられません)
        </p>
        {isSelect(property.type) && <OptionsEditor options={options} onChange={setOptions} newKey={newKey} />}
      </form>
    </Dialog>
  );
}
