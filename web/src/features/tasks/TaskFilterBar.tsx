import { ChevronDown, ListFilter, Plus } from "lucide-react";
import { useState } from "react";
import { useIsNarrow } from "../../app/useIsNarrow";
import { Button } from "../../ui/Button";
import { ActionList } from "../../ui/ActionList";
import { Chip, ChipButton } from "../../ui/Chip";
import { ColorDot } from "../../ui/ColorDot";
import { Dialog } from "../../ui/Dialog";
import { IconButton } from "../../ui/IconButton";
import { Kbd } from "../../ui/Kbd";
import { Menu } from "../../ui/Menu";
import { Picker } from "../../ui/Picker";
import { Popover } from "../../ui/Popover";
import { SegmentedControl } from "../../ui/SegmentedControl";
import { Switch } from "../../ui/Switch";
import {
  effectiveGroup,
  effectiveSort,
  groupChoices,
  optionLabel,
  sortChoices,
  type Filter,
  type Property,
  type ViewContext,
  type ViewState,
} from "./view";

// 見本 Main.dc.html のツールバー: 表示切り替え・絞り込みチップ・「+ 絞り込み」・グループ・新規タスク。
// 状態は props で受け、変更は onChange で返す(URL に書くのは経路の側)。

export type FilterDefinitions = Omit<ViewContext, "today">;

type Props = {
  state: ViewState;
  defs: FilterDefinitions;
  onChange: (next: ViewState) => void;
  // 省くと「新規タスク」を出さない(タスクを作れないロール)
  onCreate?: () => void;
  // GitHub の Issue から取り込むダイアログを開く。省くと出さない(タスクを作れないロール)
  onImportIssue?: () => void;
  // ガントの「今日へ」。省くと出さない
  onToday?: () => void;
};

type Option = { key: string; label: string; color?: string };

// 絞り込みの 1 項目。get / set は Filter と Picker のキー(文字列)の間を写す
type FilterField = {
  id: string;
  title: string;
  multiple: boolean;
  options: Option[];
  get: (f: Filter) => string[];
  set: (f: Filter, keys: string[]) => Filter;
  labelOf?: (key: string) => string;
};

const dueOptions: Option[] = [
  { key: "overdue", label: "期限切れ" },
  { key: "this-week", label: "今週" },
  { key: "none", label: "期限なし" },
];

function withList<K extends "statusIds" | "assignees" | "labelIds" | "milestoneIds">(
  f: Filter,
  name: K,
  keys: string[],
): Filter {
  const next = { ...f };
  if (keys.length > 0) next[name] = keys;
  else delete next[name];
  return next;
}

function withProperty(f: Filter, id: string, values: unknown[]): Filter {
  const properties: Record<string, unknown[]> = { ...f.properties };
  if (values.length > 0) properties[id] = values;
  else delete properties[id];
  const next: Filter = { ...f, properties };
  if (Object.keys(properties).length === 0) delete next.properties;
  return next;
}

function propertyField(p: Property, defs: FilterDefinitions): FilterField | undefined {
  const base = {
    id: `property:${p.id}`,
    title: p.name,
    multiple: true,
    get: (f: Filter) => (f.properties?.[p.id] ?? []).map(String),
  };
  switch (p.type) {
    case "single_select":
    case "multi_select":
      return {
        ...base,
        // アーカイブした選択肢は新しく選べない
        options: p.options.filter((o) => !o.archived).map((o) => ({ key: o.id, label: o.name, color: o.color })),
        set: (f, keys) => withProperty(f, p.id, keys),
        labelOf: (key) => optionLabel(p, key).label,
      };
    case "person":
      return {
        ...base,
        // サービスアカウントは人のプロパティの値にしないので、絞り込みの候補にも出さない
        options: defs.members
          .filter((m) => m.principal.kind === "user" && !m.serviceAccount)
          .map((m) => ({ key: m.principal.id, label: m.displayName })),
        set: (f, keys) => withProperty(f, p.id, keys),
        // 候補から外した人(サービスアカウント)を前から絞り込みに入れていても、名前で出す
        labelOf: (key) => defs.members.find((m) => m.principal.id === key)?.displayName ?? "不明",
      };
    case "checkbox":
      return {
        ...base,
        options: [
          { key: "true", label: "はい" },
          { key: "false", label: "いいえ" },
        ],
        set: (f, keys) => withProperty(f, p.id, keys.map((k) => k === "true")),
      };
    default:
      return undefined;
  }
}

function filterFields(defs: FilterDefinitions): FilterField[] {
  const fields: FilterField[] = [
    {
      id: "status",
      title: "ステータス",
      multiple: true,
      options: [...defs.statuses]
        .sort((a, b) => a.position - b.position)
        .map((s) => ({ key: s.id, label: s.name, color: s.color })),
      get: (f) => f.statusIds ?? [],
      set: (f, keys) => withList(f, "statusIds", keys),
    },
    {
      id: "assignee",
      title: "担当者",
      multiple: true,
      options: [
        ...defs.members.map((m) => ({ key: m.principal.id, label: m.displayName })),
        ...defs.teams.map((t) => ({ key: t.id, label: t.name })),
      ],
      get: (f) => f.assignees ?? [],
      set: (f, keys) => withList(f, "assignees", keys),
    },
    {
      id: "label",
      title: "ラベル",
      multiple: true,
      options: defs.labels.map((l) => ({ key: l.id, label: l.name, color: l.color })),
      get: (f) => f.labelIds ?? [],
      set: (f, keys) => withList(f, "labelIds", keys),
    },
    {
      id: "milestone",
      title: "マイルストーン",
      multiple: true,
      options: [
        ...defs.milestones.map((m) => ({ key: m.id, label: m.name })),
        { key: "none", label: "マイルストーンなし" },
      ],
      get: (f) => f.milestoneIds ?? [],
      set: (f, keys) => withList(f, "milestoneIds", keys),
    },
    {
      id: "due",
      title: "期限",
      multiple: false,
      options: dueOptions,
      get: (f) => (f.due ? [f.due] : []),
      set: (f, keys) => {
        const next = { ...f };
        const due = dueOptions.find((o) => o.key === keys[0])?.key as Filter["due"];
        if (due) next.due = due;
        else delete next.due;
        return next;
      },
    },
  ];
  for (const p of defs.properties) {
    const field = propertyField(p, defs);
    if (field) fields.push(field);
  }
  return fields;
}

function chipText(field: FilterField, keys: string[]): string {
  const names = keys.map(
    (k) => field.options.find((o) => o.key === k)?.label ?? field.labelOf?.(k) ?? "不明",
  );
  return `${field.title}: ${names.join("、")}`;
}

function AddFilter({ fields, filter, onChange }: { fields: FilterField[]; filter: Filter; onChange: (f: Filter) => void }) {
  const [open, setOpen] = useState(false);
  const [fieldId, setFieldId] = useState<string | null>(null);
  const field = fields.find((f) => f.id === fieldId);

  return (
    <Popover
      label="絞り込み"
      open={open}
      onOpenChange={(next) => {
        setOpen(next);
        // 閉じたら次は項目の選択から始める
        if (!next) setFieldId(null);
      }}
      trigger={
        <ChipButton>
          <Plus aria-hidden="true" className="size-3.5" strokeWidth={2} />
          絞り込み
        </ChipButton>
      }
    >
      {field === undefined ? (
        <ActionList items={fields.map((f) => ({ key: f.id, label: f.title, onSelect: () => setFieldId(f.id) }))} />
      ) : (
        <Picker
          items={field.options}
          getKey={(o) => o.key}
          getLabel={(o) => o.label}
          renderItem={(o) => (
            <>
              {o.color && <ColorDot color={o.color} />}
              {o.label}
            </>
          )}
          selected={field.get(filter)}
          multiple={field.multiple}
          onChange={(keys) => {
            onChange(field.set(filter, keys));
            if (!field.multiple) setOpen(false);
          }}
          placeholder={`${field.title}で絞り込む…`}
        />
      )}
    </Popover>
  );
}

// Menu の trigger は Radix が属性を付けるので、部品(Button)をそのまま渡す
function menuTrigger(text: string) {
  return (
    <Button variant="secondary" size="sm">
      {text}
      <ChevronDown aria-hidden="true" className="size-3.5 text-ink-sub" strokeWidth={2} />
    </Button>
  );
}

// 今の絞り込みのチップ(× で外す)
function ActiveChips({
  fields,
  filter,
  onChange,
}: {
  fields: FilterField[];
  filter: Filter;
  onChange: (f: Filter) => void;
}) {
  return fields
    .map((field) => ({ field, keys: field.get(filter) }))
    .filter(({ keys }) => keys.length > 0)
    .map(({ field, keys }) => (
      <Chip
        key={field.id}
        tone="accent"
        removeLabel={`${field.title}の絞り込みを外す`}
        onRemove={() => onChange(field.set(filter, []))}
      >
        {chipText(field, keys)}
      </Chip>
    ));
}

// 表示ごとの設定: リストはグループと並べ替え、ボードは列、ガントは目盛り
function ViewOptions({ state, defs, onChange }: Pick<Props, "state" | "defs" | "onChange">) {
  const groups = groupChoices(defs.properties);
  const group = effectiveGroup(state.group, defs.properties);
  const sorts = sortChoices(defs.properties);
  const sort = effectiveSort(state.sort, defs.properties);
  // ボードの列は ステータス か 単一選択のプロパティ
  const columns = [
    { key: "status", label: "ステータス" },
    ...defs.properties.filter((p) => p.type === "single_select").map((p) => ({ key: p.id, label: p.name })),
  ];
  const board = columns.find((c) => c.key === state.board) ?? columns[0];

  return (
    <>
      <Switch
        label="サブタスクを表示"
        checked={!state.filter.hideSubtasks}
        onCheckedChange={(show) => {
          // オンが既定なので、オンに戻すときはキーごと消す
          const filter = { ...state.filter };
          if (show) delete filter.hideSubtasks;
          else filter.hideSubtasks = true;
          onChange({ ...state, filter });
        }}
      />
      {state.view === "list" && (
        <>
          <Menu
            trigger={menuTrigger(`グループ: ${groups.find((c) => c.key === group)?.label}`)}
            items={groups.map((c) => ({
              key: c.key,
              label: c.label,
              checked: c.key === group,
              onSelect: () => onChange({ ...state, group: c.key }),
            }))}
          />
          <Menu
            trigger={menuTrigger(`並べ替え: ${sorts.find((c) => c.key === sort)?.label}`)}
            items={sorts.map((c) => ({
              key: c.key,
              label: c.label,
              checked: c.key === sort,
              onSelect: () => onChange({ ...state, sort: c.key }),
            }))}
          />
        </>
      )}
      {state.view === "board" && (
        <Menu
          trigger={menuTrigger(`列: ${board.label}`)}
          items={columns.map((c) => ({
            // 名前はプロパティと既定の項目で重なりうるので、key で見分ける
            key: c.key,
            label: c.label,
            checked: c.key === board.key,
            onSelect: () => onChange({ ...state, board: c.key }),
          }))}
        />
      )}
      {state.view === "gantt" && (
        <SegmentedControl
          label="目盛り"
          value={state.scale}
          onChange={(scale) => onChange({ ...state, scale: scale as ViewState["scale"] })}
          items={[
            { value: "day", label: "日" },
            { value: "week", label: "週" },
            { value: "month", label: "月" },
          ]}
        />
      )}
    </>
  );
}

function ViewSwitch({ state, onChange }: Pick<Props, "state" | "onChange">) {
  return (
    <SegmentedControl
      label="表示"
      value={state.view}
      onChange={(view) => onChange({ ...state, view: view as ViewState["view"] })}
      items={[
        { value: "list", label: "リスト" },
        { value: "board", label: "ボード" },
        { value: "gantt", label: "ガント" },
      ]}
    />
  );
}

function TodayButton({ onToday }: { onToday: () => void }) {
  return (
    <Button variant="secondary" size="sm" onClick={onToday} aria-keyshortcuts="T">
      今日へ
      {/* キーボードの無いスマホでは出さない */}
      <span aria-hidden="true" className="max-[839px]:hidden">
        <Kbd>T</Kbd>
      </span>
    </Button>
  );
}

// スマホ(見本 A-mobile): 表示切り替えと「絞り込みと表示」のボタンだけを並べ、絞り込みの追加と表示ごとの設定はダイアログで出す。
// 今の絞り込みのチップは下に並べて、見えて外せるようにする。新規タスクは画面の右下のボタン(TasksTab)
function NarrowFilterBar({ state, defs, onChange, onToday, onImportIssue }: Props) {
  const [open, setOpen] = useState(false);
  const fields = filterFields(defs);
  const chipCount = fields.filter((f) => f.get(state.filter).length > 0).length;
  // サブタスクを隠しているのもダイアログの中のスイッチなので、外から見えるよう 1 件に数える
  const count = chipCount + (state.filter.hideSubtasks ? 1 : 0);
  const setFilter = (filter: Filter) => onChange({ ...state, filter });

  return (
    <div className="flex flex-col gap-2">
      <div className="flex items-center gap-1.5">
        <div className="min-w-0 flex-1">
          <ViewSwitch state={state} onChange={onChange} />
        </div>
        {onToday && <TodayButton onToday={onToday} />}
        {onImportIssue && (
          <Button variant="secondary" size="sm" onClick={onImportIssue} className="max-[839px]:min-h-11">
            Issue から取り込む
          </Button>
        )}
        <IconButton
          label={count > 0 ? `絞り込みと表示(絞り込み ${count} 件)` : "絞り込みと表示"}
          // タップ対象 44px(Ruling 6: 部品でなく画面側で取る)
          className="max-[839px]:size-11"
          onClick={() => setOpen(true)}
          icon={<ListFilter aria-hidden="true" className="size-5" strokeWidth={1.8} />}
        />
      </div>
      {chipCount > 0 && (
        <div className="flex flex-wrap items-center gap-1.5">
          <ActiveChips fields={fields} filter={state.filter} onChange={setFilter} />
        </div>
      )}
      <Dialog open={open} onOpenChange={setOpen} title="絞り込みと表示">
        <div className="flex flex-col gap-4">
          <div className="flex flex-wrap items-center gap-1.5">
            <ActiveChips fields={fields} filter={state.filter} onChange={setFilter} />
            <AddFilter fields={fields} filter={state.filter} onChange={setFilter} />
          </div>
          <div className="flex flex-wrap items-center gap-1.5">
            <ViewOptions state={state} defs={defs} onChange={onChange} />
          </div>
        </div>
      </Dialog>
    </div>
  );
}

export function TaskFilterBar(props: Props) {
  const narrow = useIsNarrow();
  if (narrow) return <NarrowFilterBar {...props} />;

  const { state, defs, onChange, onCreate, onImportIssue, onToday } = props;
  const fields = filterFields(defs);
  const setFilter = (filter: Filter) => onChange({ ...state, filter });
  return (
    <div className="flex flex-wrap items-center justify-between gap-2">
      <div className="flex flex-wrap items-center gap-1.5">
        <ViewSwitch state={state} onChange={onChange} />
        <span aria-hidden="true" className="mx-0.5 h-4.5 w-px bg-line" />
        <ActiveChips fields={fields} filter={state.filter} onChange={setFilter} />
        <AddFilter fields={fields} filter={state.filter} onChange={setFilter} />
      </div>
      <div className="flex items-center gap-1.5">
        <ViewOptions state={state} defs={defs} onChange={onChange} />
        {onToday && <TodayButton onToday={onToday} />}
        {onImportIssue && (
          <Button variant="secondary" size="sm" onClick={onImportIssue}>
            Issue から取り込む
          </Button>
        )}
        {onCreate && (
          <Button variant="primary" size="sm" onClick={onCreate} aria-keyshortcuts="C">
            新規タスク
            <span aria-hidden="true">
              <Kbd tone="onAccent">C</Kbd>
            </span>
          </Button>
        )}
      </div>
    </div>
  );
}
