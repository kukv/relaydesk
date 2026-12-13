import type { UseQueryResult } from "@tanstack/react-query";
import { ChevronDown, Plus, Trash2 } from "lucide-react";
import { useState, type ReactNode } from "react";
import { Button } from "../../ui/Button";
import { ColorDot } from "../../ui/ColorDot";
import { cx } from "../../ui/cx";
import { Dialog } from "../../ui/Dialog";
import { ErrorState } from "../../ui/ErrorState";
import { IconButton } from "../../ui/IconButton";
import { Picker } from "../../ui/Picker";
import { Popover } from "../../ui/Popover";
import { Select, type SelectOption } from "../../ui/Select";
import { Spinner } from "../../ui/Spinner";
import { TextArea } from "../../ui/TextArea";
import { TextField } from "../../ui/TextField";
import { failedMessage, useWorkspaceProperties } from "../settings/useSettings";
import { PropertyEditor } from "../task/PropertyEditor";
import { assigneeChoices } from "../tasks/assignees";
import { useLabels, useProjectProperties, useStatuses, useTeams } from "../tasks/useTasks";
import { categories, visibleProperties, type Property, type StatusCategory } from "../tasks/view";
import { useMembers } from "../workspace/useMembers";
import {
  containsChoices,
  emptyForm,
  fromRule,
  missingFields,
  newAction,
  newCondition,
  operatorsFor,
  statusRefUsable,
  takesValue,
  toInput,
  type MissingField,
  type Operator,
  type RuleForm,
  type RuleRow,
} from "./ruleForm";
import { fieldNames, type RuleLookups } from "./ruleText";
import {
  useRuleMutations,
  type Rule,
  type RuleAction,
  type RuleCondition,
  type RuleTrigger,
  type StatusRef,
} from "./useRules";

type Props = {
  workspaceId: string;
  // 渡せばそのプロジェクトの層に作る(編集では rule の層のまま)
  projectId?: string;
  // 渡せば編集、省けば作成
  rule?: Rule;
  open: boolean;
  onOpenChange: (open: boolean) => void;
};

/** ルールを作る・変えるダイアログ。中身の検証はサーバが行い、400 の文はダイアログの中に出す。 */
export function RuleEditorDialog(props: Props) {
  // 開くたびに入力を今のルール(か空)から始める(閉じている間は描かない)
  if (!props.open) return null;
  return props.projectId === undefined ? (
    <WorkspaceEditor {...props} />
  ) : (
    <ProjectEditor {...props} projectId={props.projectId} />
  );
}

// ワークスペースのルールは、共通の定義のうちアーカイブしていないものだけを使える
function WorkspaceEditor(props: Props) {
  const properties = useWorkspaceProperties(props.workspaceId);
  return <Editor {...props} properties={properties} propertyList={properties.data?.filter((p) => !p.archived)} />;
}

// プロジェクトのルールは、そのプロジェクトで使うプロパティ(選んだ共通の定義と専用の定義)だけを使える
function ProjectEditor(props: Props & { projectId: string }) {
  const properties = useProjectProperties(props.workspaceId, props.projectId);
  return (
    <Editor
      {...props}
      properties={properties}
      propertyList={properties.data === undefined ? undefined : visibleProperties(properties.data)}
    />
  );
}

function Editor({
  workspaceId,
  projectId,
  rule,
  onOpenChange,
  properties,
  propertyList,
}: Props & {
  properties: UseQueryResult<unknown>;
  propertyList: Property[] | undefined;
}) {
  const catalog = {
    statuses: useStatuses(workspaceId),
    labels: useLabels(workspaceId),
    members: useMembers(workspaceId),
    teams: useTeams(workspaceId),
  };
  const mutations = useRuleMutations(workspaceId);
  const [form, setForm] = useState<RuleForm>(() => (rule === undefined ? emptyForm() : fromRule(rule)));
  // 一度保存を押したら、未入力の項目に印を付ける(開いたばかりの空の行には付けない)
  const [checked, setChecked] = useState(false);
  const save = rule === undefined ? mutations.create : mutations.update;
  const close = { onSuccess: () => onOpenChange(false) };
  let missing = new Map<string, MissingField[]>();
  const onSave = () => {
    if (missing.size > 0) {
      setChecked(true);
      return;
    }
    const body = toInput(form);
    if (rule === undefined) mutations.create.mutate({ projectId, body }, close);
    else mutations.update.mutate({ ruleId: rule.id, body }, close);
  };

  const queries = [properties, ...Object.values(catalog)];
  const failed = queries.filter((q) => q.isError && q.data === undefined);
  let content: ReactNode;
  let ready = false;
  if (failed.length > 0) {
    content = (
      <ErrorState
        message="ルールの編集に要る設定を読み込めませんでした"
        onRetry={() => failed.forEach((q) => void q.refetch())}
        retrying={queries.some((q) => q.isFetching)}
      />
    );
  } else if (
    propertyList === undefined ||
    catalog.statuses.data === undefined ||
    catalog.labels.data === undefined ||
    catalog.members.data === undefined ||
    catalog.teams.data === undefined
  ) {
    content = (
      <div className="flex justify-center p-6 text-ink-sub">
        <Spinner />
      </div>
    );
  } else {
    const lookups: RuleLookups = {
      statuses: catalog.statuses.data,
      labels: catalog.labels.data,
      members: catalog.members.data,
      teams: catalog.teams.data,
      properties: propertyList,
    };
    missing = missingFields(form, lookups);
    content = <FormBody form={form} setForm={setForm} lookups={lookups} missing={checked ? missing : undefined} />;
    ready = true;
  }

  return (
    <Dialog
      open
      onOpenChange={onOpenChange}
      title={rule === undefined ? "ルールを追加" : "ルールを編集"}
      footer={
        // 文が長いときは、ボタンの横で細い列に詰めず、ボタンの上の行に折り返す
        <div className="flex flex-1 flex-wrap items-center justify-end gap-2">
          {checked && missing.size > 0 ? (
            <p role="alert" className="m-0 min-w-48 flex-1 text-xs text-danger-ink">
              未入力の項目があります
            </p>
          ) : (
            save.isError && (
              <p role="alert" className="m-0 min-w-48 flex-1 text-xs text-danger-ink">
                {failedMessage(save.error, "ルールを保存できませんでした", "画面を開き直してください")}
              </p>
            )
          )}
          <Button variant="secondary" onClick={() => onOpenChange(false)}>
            キャンセル
          </Button>
          <Button
            variant="primary"
            loading={save.isPending}
            disabled={!ready || form.name.trim() === ""}
            onClick={onSave}
          >
            保存
          </Button>
        </div>
      }
    >
      {content}
    </Dialog>
  );
}

// ---- 入力欄 ----

type SetForm = (update: (form: RuleForm) => RuleForm) => void;

// 未入力の印。fields に field があれば、入力欄の下に出す文を返す
type Missing = MissingField[] | undefined;
const chooseError = (fields: Missing, field: MissingField) => (fields?.includes(field) ? "選んでください" : undefined);
const inputError = (fields: Missing, field: MissingField) => (fields?.includes(field) ? "入力してください" : undefined);

function FormBody({
  form,
  setForm,
  lookups,
  missing,
}: {
  form: RuleForm;
  setForm: SetForm;
  lookups: RuleLookups;
  // 印を付けるときだけ渡す(行のキー → 未入力の項目)
  missing: Map<string, MissingField[]> | undefined;
}) {
  const setTrigger = (trigger: RuleTrigger) => setForm((f) => ({ ...f, trigger }));
  const setCondition = (key: string, value: RuleCondition) =>
    setForm((f) => ({
      ...f,
      conditions: f.conditions.map((r) => (r.key === key ? { key, value } : r)),
    }));
  const setAction = (key: string, value: RuleAction) =>
    setForm((f) => ({
      ...f,
      actions: f.actions.map((r) => (r.key === key ? { key, value } : r)),
    }));

  return (
    <div className="flex flex-col gap-4">
      <TextField label="名前" value={form.name} onChange={(e) => setForm((f) => ({ ...f, name: e.target.value }))} />
      <TriggerFields
        trigger={form.trigger}
        onChange={setTrigger}
        lookups={lookups}
        missing={missing?.get("trigger")}
      />
      <RowSection
        title="条件"
        description="すべてを満たすときに動きます"
        addLabel="条件を追加"
        onAdd={() =>
          setForm((f) => ({
            ...f,
            conditions: [...f.conditions, newCondition()],
          }))
        }
      >
        {form.conditions.map((row, i) => (
          <RowFrame
            key={row.key}
            title={`条件 ${i + 1}`}
            onRemove={() =>
              setForm((f) => ({
                ...f,
                conditions: f.conditions.filter((r) => r.key !== row.key),
              }))
            }
          >
            <ConditionFields
              name={`条件 ${i + 1}`}
              condition={row.value}
              onChange={(v) => setCondition(row.key, v)}
              lookups={lookups}
              missing={missing?.get(row.key)}
            />
          </RowFrame>
        ))}
      </RowSection>
      <RowSection
        title="アクション"
        description="上から順に行います"
        addLabel="アクションを追加"
        onAdd={() => setForm((f) => ({ ...f, actions: [...f.actions, newAction()] }))}
      >
        {form.actions.map((row: RuleRow<RuleAction>, i) => (
          <RowFrame
            key={row.key}
            title={`アクション ${i + 1}`}
            onRemove={() =>
              setForm((f) => ({
                ...f,
                actions: f.actions.filter((r) => r.key !== row.key),
              }))
            }
          >
            <ActionFields
              name={`アクション ${i + 1}`}
              action={row.value}
              onChange={(v) => setAction(row.key, v)}
              lookups={lookups}
              missing={missing?.get(row.key)}
            />
          </RowFrame>
        ))}
      </RowSection>
    </div>
  );
}

function RowSection({
  title,
  description,
  addLabel,
  onAdd,
  children,
}: {
  title: string;
  description: string;
  addLabel: string;
  onAdd: () => void;
  children: ReactNode;
}) {
  return (
    <section className="flex flex-col gap-2">
      <div className="flex items-center gap-2">
        <h3 className="m-0 text-xs font-medium text-ink">{title}</h3>
        <span className="flex-1 text-xs text-ink-sub">{description}</span>
        <Button variant="secondary" size="sm" onClick={onAdd}>
          <Plus aria-hidden="true" className="size-3.5" strokeWidth={2} />
          {addLabel}
        </Button>
      </div>
      {children}
    </section>
  );
}

// 条件・アクションの 1 行: 見出しと削除、その下に種類 → 値の入力欄
function RowFrame({ title, onRemove, children }: { title: string; onRemove: () => void; children: ReactNode }) {
  return (
    <div className="flex flex-col gap-2 rounded-control border border-line-soft p-2.5">
      <div className="flex items-center gap-2">
        <span className="flex-1 text-xs text-ink-sub">{title}</span>
        <IconButton
          size="sm"
          label={`${title} を削除`}
          onClick={onRemove}
          icon={<Trash2 aria-hidden="true" className="size-3.5" strokeWidth={2} />}
        />
      </div>
      <div className="grid grid-cols-1 gap-2 min-[840px]:grid-cols-3">{children}</div>
    </div>
  );
}

// ---- ステータスの指定(StatusRef)----
// Radix の Select は "" を値に使えないので、「どれでも」「分類」「個別のステータス」を文字列で表す

const anyStatus = "any";

// 消えた・(アクションでは)重複扱いのステータスは選択肢に無いので、空欄でなく placeholder を出す
function refValue(ref: StatusRef | undefined, lookups: RuleLookups, allowAny: boolean, forAction: boolean): string | undefined {
  if (ref === undefined) return allowAny ? anyStatus : undefined;
  if (!statusRefUsable(ref, lookups, forAction)) return undefined;
  return ref.category !== undefined ? `category:${ref.category}` : `status:${ref.statusId}`;
}

function parseRef(value: string): StatusRef | undefined {
  if (value.startsWith("category:")) return { category: value.slice("category:".length) as StatusCategory };
  if (value.startsWith("status:")) return { statusId: value.slice("status:".length) };
  return undefined;
}

// 分類 → 個別のステータスの順。アクションでは重複扱いのステータスを出さない(重複元を指定できないため)
function statusOptions(lookups: RuleLookups, opts: { allowAny?: boolean; forAction?: boolean } = {}): SelectOption[] {
  return [
    ...(opts.allowAny ? [{ value: anyStatus, label: "どれでも" }] : []),
    ...categories.map((c) => ({
      value: `category:${c.key}`,
      label: `${c.label}(分類)`,
    })),
    ...[...lookups.statuses]
      .filter((s) => !(opts.forAction && s.duplicate))
      .sort((a, b) => a.position - b.position)
      .map((s) => ({
        value: `status:${s.id}`,
        label: (
          <span className="flex min-w-0 items-center gap-2">
            <ColorDot color={s.color} />
            <span className="truncate">{s.name}</span>
          </span>
        ),
        text: s.name,
      })),
  ];
}

function StatusRefSelect({
  label,
  value,
  onChange,
  lookups,
  allowAny,
  forAction,
  hideLabel,
  error,
}: {
  label: string;
  value: StatusRef | undefined;
  onChange: (ref: StatusRef | undefined) => void;
  lookups: RuleLookups;
  allowAny?: boolean;
  forAction?: boolean;
  hideLabel?: boolean;
  error?: string;
}) {
  return (
    <Select
      label={label}
      hideLabel={hideLabel}
      error={error}
      value={refValue(value, lookups, allowAny ?? false, forAction ?? false)}
      onValueChange={(v) => onChange(parseRef(v))}
      options={statusOptions(lookups, { allowAny, forAction })}
      placeholder="ステータスを選ぶ"
    />
  );
}

// ---- トリガー ----

const triggerOptions: SelectOption[] = [
  { value: "task_created", label: "タスクの作成" },
  { value: "task_updated", label: "タスクの更新" },
  { value: "status_changed", label: "ステータスの変更" },
  { value: "comment_added", label: "コメントの追加" },
  // GitHub 連携が無効でも出す(既定のルールの PR のトリガーを読めるように)
  { value: "pull_request_opened", label: "PR が作られたとき" },
  { value: "pull_request_merged", label: "PR がマージされたとき" },
  { value: "pull_request_closed", label: "PR がマージされずに閉じられたとき" },
  { value: "pull_request_reviewed", label: "PR がレビューされたとき" },
];

// レビューの結果。Select は空の値を持てないので、「どちらでも」(review を省く)は印の値で持つ
const anyReview = "any";
const reviewOptions: SelectOption[] = [
  { value: anyReview, label: "承認・変更の要求のどちらでも" },
  { value: "approved", label: "承認" },
  { value: "changes_requested", label: "変更の要求" },
];

function TriggerFields({
  trigger,
  onChange,
  lookups,
  missing,
}: {
  trigger: RuleTrigger;
  onChange: (t: RuleTrigger) => void;
  lookups: RuleLookups;
  missing: Missing;
}) {
  return (
    <div className="flex flex-col gap-2">
      <Select
        label="トリガー"
        value={trigger.kind}
        onValueChange={(kind) => onChange({ kind: kind as RuleTrigger["kind"] })}
        options={triggerOptions}
      />
      {trigger.kind === "task_updated" && (
        <FieldsPicker
          fields={trigger.fields ?? []}
          onChange={(fields) => onChange({ ...trigger, fields })}
          lookups={lookups}
        />
      )}
      {trigger.kind === "status_changed" && (
        <div className="grid grid-cols-2 gap-2">
          <StatusRefSelect
            label="変更前"
            value={trigger.from}
            onChange={(from) => onChange({ ...trigger, from })}
            lookups={lookups}
            allowAny
            error={chooseError(missing, "from")}
          />
          <StatusRefSelect
            label="変更後"
            value={trigger.to}
            onChange={(to) => onChange({ ...trigger, to })}
            lookups={lookups}
            allowAny
            error={chooseError(missing, "to")}
          />
        </div>
      )}
      {trigger.kind === "pull_request_reviewed" && (
        <Select
          label="レビューの結果"
          value={trigger.review ?? anyReview}
          onValueChange={(v) =>
            onChange({ ...trigger, review: v === anyReview ? undefined : (v as RuleTrigger["review"]) })
          }
          options={reviewOptions}
        />
      )}
    </div>
  );
}

// 更新のトリガーで見る項目(任意・複数)。選ばなければどの項目の変更でも動く
function FieldsPicker({
  fields,
  onChange,
  lookups,
}: {
  fields: string[];
  onChange: (fields: string[]) => void;
  lookups: RuleLookups;
}) {
  const items = [
    ...Object.entries(fieldNames).map(([key, label]) => ({ key, label })),
    ...lookups.properties.map((p) => ({
      key: `property:${p.id}`,
      label: p.name,
    })),
  ];
  // 選べなくなった項目(消えた・使わなくなったプロパティ)は、外せるように残す
  const all = [
    ...items,
    ...fields.filter((f) => !items.some((i) => i.key === f)).map((key) => ({ key, label: "不明なプロパティ" })),
  ];
  const text =
    fields.length === 0 ? "どの項目でも" : fields.map((f) => all.find((i) => i.key === f)?.label ?? f).join("・");
  return (
    <div className="flex flex-col gap-1">
      <span className="text-xs font-medium text-ink">変わった項目</span>
      <Popover
        label="変わった項目"
        trigger={
          <Button variant="secondary" aria-label={`変わった項目: ${text}`} className="justify-between">
            <span className="truncate">{text}</span>
            <ChevronDown aria-hidden="true" className="size-3.5 text-ink-sub" strokeWidth={2} />
          </Button>
        }
      >
        <Picker
          items={all}
          getKey={(i) => i.key}
          getLabel={(i) => i.label}
          selected={fields}
          multiple
          onChange={onChange}
          placeholder="項目を探す…"
        />
      </Popover>
    </div>
  );
}

// ---- 条件 ----

const conditionKinds: SelectOption[] = [
  { value: "status", label: "ステータス" },
  { value: "label", label: "ラベル" },
  { value: "property", label: "プロパティ" },
  { value: "is_subtask", label: "子タスクかどうか" },
  { value: "all_pull_requests_merged", label: "紐づいた PR がすべてマージ済み" },
];

function newConditionOf(kind: RuleCondition["kind"]): RuleCondition {
  switch (kind) {
    case "label":
      return { kind, op: "contains" };
    case "is_subtask":
      return { kind, subtask: true };
    case "all_pull_requests_merged":
      return { kind };
    default:
      return { kind, op: "eq" };
  }
}

// 比べ方の文。チェックボックスの「空」は値が無いことで、いいえ(false)は空でない
function operatorLabel(op: Operator, type: Property["type"]): string {
  switch (op) {
    case "eq":
      return "と等しい";
    case "neq":
      return "と等しくない";
    case "empty":
      return "が空(値が無い)";
    case "not_empty":
      return "が空でない(値がある)";
    case "contains":
      return "を含む";
    case "not_contains":
      return "を含まない";
    case "gt":
      return type === "date" ? "より後" : "より大きい";
    case "lt":
      return type === "date" ? "より前" : "より小さい";
  }
}

const isContains = (op: Operator | undefined) => op === "contains" || op === "not_contains";

// 新しく選んだプロパティ・比べ方の値の始まり。チェックボックスは「いいえ」を値として持つ(値なしと区別する)
const initialValue = (property: Property | undefined, op: Operator | undefined) =>
  property?.type === "checkbox" && !isContains(op) ? false : undefined;

function ConditionFields({
  name,
  condition: c,
  onChange,
  lookups,
  missing,
}: {
  name: string;
  condition: RuleCondition;
  onChange: (c: RuleCondition) => void;
  lookups: RuleLookups;
  missing: Missing;
}) {
  const kind = (
    <Select
      label={`${name} の種類`}
      hideLabel
      value={c.kind}
      onValueChange={(k) => onChange(newConditionOf(k as RuleCondition["kind"]))}
      options={conditionKinds}
    />
  );
  switch (c.kind) {
    case "all_pull_requests_merged":
      return kind;
    case "status":
      return (
        <>
          {kind}
          <Select
            label={`${name} の比べ方`}
            hideLabel
            value={c.op}
            onValueChange={(op) => onChange({ ...c, op: op as Operator })}
            options={[
              { value: "eq", label: "が次のとき" },
              { value: "neq", label: "が次でないとき" },
            ]}
          />
          <StatusRefSelect
            label={`${name} のステータス`}
            hideLabel
            value={c.status}
            onChange={(status) => onChange({ ...c, status })}
            lookups={lookups}
            error={chooseError(missing, "status")}
          />
        </>
      );
    case "label":
      return (
        <>
          {kind}
          <Select
            label={`${name} の比べ方`}
            hideLabel
            value={c.op}
            onValueChange={(op) => onChange({ ...c, op: op as Operator })}
            options={[
              { value: "contains", label: "に次を含む" },
              { value: "not_contains", label: "に次を含まない" },
            ]}
          />
          <LabelSelect
            label={`${name} のラベル`}
            value={c.labelId}
            onChange={(labelId) => onChange({ ...c, labelId })}
            lookups={lookups}
            error={chooseError(missing, "label")}
          />
        </>
      );
    case "is_subtask":
      return (
        <>
          {kind}
          <Select
            label={`${name} の値`}
            hideLabel
            value={String(c.subtask ?? true)}
            onValueChange={(v) => onChange({ ...c, subtask: v === "true" })}
            options={[
              { value: "true", label: "子タスクである" },
              { value: "false", label: "子タスクでない" },
            ]}
          />
        </>
      );
    case "property": {
      const property = lookups.properties.find((p) => p.id === c.propertyId);
      return (
        <>
          {kind}
          <PropertySelect
            label={`${name} のプロパティ`}
            value={c.propertyId}
            lookups={lookups}
            error={chooseError(missing, "property")}
            onChange={(next) => {
              const op = c.op !== undefined && operatorsFor(next.type).includes(c.op) ? c.op : "eq";
              onChange({
                ...c,
                propertyId: next.id,
                op,
                value: initialValue(next, op),
              });
            }}
          />
          {property !== undefined && (
            <Select
              label={`${name} の比べ方`}
              hideLabel
              value={c.op}
              onValueChange={(v) => {
                const op = v as Operator;
                // 含む・含まないは値が 1 つ、他は定義の型の値なので、形が変わるときは値を空に戻す
                const value = isContains(op) === isContains(c.op) ? c.value : initialValue(property, op);
                onChange({ ...c, op, value });
              }}
              options={operatorsFor(property.type).map((op) => ({
                value: op,
                label: operatorLabel(op, property.type),
              }))}
            />
          )}
          {property !== undefined && takesValue(c.op) && (
            <PropertyValueField
              label={`${name} の値`}
              property={property}
              single={isContains(c.op)}
              value={c.value}
              onChange={(value) => onChange({ ...c, value })}
              lookups={lookups}
              missing={missing?.includes("value") ?? false}
            />
          )}
        </>
      );
    }
  }
}

function LabelSelect({
  label,
  value,
  onChange,
  lookups,
  error,
}: {
  label: string;
  value: string | undefined;
  onChange: (id: string) => void;
  lookups: RuleLookups;
  error?: string;
}) {
  return (
    <Select
      label={label}
      hideLabel
      error={error}
      value={value !== undefined && lookups.labels.some((l) => l.id === value) ? value : undefined}
      onValueChange={onChange}
      placeholder="ラベルを選ぶ"
      options={lookups.labels.map((l) => ({
        value: l.id,
        label: (
          <span className="flex min-w-0 items-center gap-2">
            <ColorDot color={l.color} />
            <span className="truncate">{l.name}</span>
          </span>
        ),
        text: l.name,
      }))}
    />
  );
}

function PropertySelect({
  label,
  value,
  onChange,
  lookups,
  error,
}: {
  label: string;
  value: string | undefined;
  onChange: (property: Property) => void;
  lookups: RuleLookups;
  error?: string;
}) {
  return (
    <Select
      label={label}
      hideLabel
      error={error}
      value={value !== undefined && lookups.properties.some((p) => p.id === value) ? value : undefined}
      onValueChange={(id) => {
        const property = lookups.properties.find((p) => p.id === id);
        if (property !== undefined) onChange(property);
      }}
      placeholder="プロパティを選ぶ"
      options={lookups.properties.map((p) => ({ value: p.id, label: p.name }))}
    />
  );
}

// プロパティの値。含む・含まない(single)は選択肢か人を 1 つ、他は詳細のプロパティの欄と同じ入力
function PropertyValueField({
  label,
  property,
  single,
  value,
  onChange,
  lookups,
  missing,
}: {
  label: string;
  property: Property;
  single: boolean;
  value: unknown;
  onChange: (value: unknown) => void;
  lookups: RuleLookups;
  missing: boolean;
}) {
  if (single) {
    const options = containsChoices(property, lookups);
    return (
      <Select
        label={label}
        hideLabel
        value={typeof value === "string" && options.some((o) => o.value === value) ? value : undefined}
        onValueChange={onChange}
        placeholder="値を選ぶ"
        options={options}
        error={missing ? "選んでください" : undefined}
      />
    );
  }
  // 文字・数値・URL・日付は入力欄が枠を持つ。選択肢・人・チェックボックスは枠が無いので囲む
  const framed = !["text", "number", "url", "date"].includes(property.type);
  return (
    <div className="flex flex-col gap-1">
      <div
        className={cx(
          "flex min-h-8 items-center",
          framed && "rounded-control border px-1",
          framed && (missing ? "border-danger" : "border-line"),
        )}
        aria-label={label}
        aria-invalid={missing ? true : undefined}
        role="group"
      >
        <PropertyEditor
          property={property}
          value={value}
          members={lookups.members}
          // 消す(null)は「値をまだ決めていない」にする
          onChange={(v) => onChange(v === null ? undefined : v)}
        />
      </div>
      {missing && <p className="m-0 text-xs text-danger-ink">入力してください</p>}
    </div>
  );
}

// ---- アクション ----

const actionKinds: SelectOption[] = [
  { value: "set_status", label: "ステータスを変える" },
  { value: "set_property", label: "プロパティを変える" },
  { value: "add_label", label: "ラベルを足す" },
  { value: "remove_label", label: "ラベルを外す" },
  { value: "add_assignee", label: "担当者を足す" },
  { value: "remove_assignee", label: "担当者を外す" },
  { value: "post_comment", label: "コメントを書く" },
];

function ActionFields({
  name,
  action: a,
  onChange,
  lookups,
  missing,
}: {
  name: string;
  action: RuleAction;
  onChange: (a: RuleAction) => void;
  lookups: RuleLookups;
  missing: Missing;
}) {
  const target = (
    <Select
      label={`${name} の対象`}
      hideLabel
      value={a.target}
      onValueChange={(t) => onChange({ ...a, target: t as RuleAction["target"] })}
      options={[
        { value: "self", label: "このタスク" },
        { value: "children", label: "子タスク" },
      ]}
    />
  );
  const kind = (
    <Select
      label={`${name} の種類`}
      hideLabel
      value={a.kind}
      onValueChange={(k) => onChange({ kind: k as RuleAction["kind"], target: a.target })}
      options={actionKinds}
    />
  );
  switch (a.kind) {
    case "set_status":
      return (
        <>
          {target}
          {kind}
          <StatusRefSelect
            label={`${name} のステータス`}
            hideLabel
            value={a.status}
            onChange={(status) => onChange({ ...a, status })}
            lookups={lookups}
            forAction
            error={chooseError(missing, "status")}
          />
        </>
      );
    case "set_property": {
      const property = lookups.properties.find((p) => p.id === a.propertyId);
      return (
        <>
          {target}
          {kind}
          <PropertySelect
            label={`${name} のプロパティ`}
            value={a.propertyId}
            lookups={lookups}
            error={chooseError(missing, "property")}
            onChange={(next) =>
              onChange({
                ...a,
                propertyId: next.id,
                value: initialValue(next, "eq"),
              })
            }
          />
          {property !== undefined && (
            <div className="min-[840px]:col-span-3">
              <PropertyValueField
                label={`${name} の値`}
                property={property}
                single={false}
                value={a.value}
                onChange={(value) => onChange({ ...a, value })}
                lookups={lookups}
                missing={missing?.includes("value") ?? false}
              />
            </div>
          )}
        </>
      );
    }
    case "add_label":
    case "remove_label":
      return (
        <>
          {target}
          {kind}
          <LabelSelect
            label={`${name} のラベル`}
            value={a.labelId}
            onChange={(labelId) => onChange({ ...a, labelId })}
            lookups={lookups}
            error={chooseError(missing, "label")}
          />
        </>
      );
    case "add_assignee":
    case "remove_assignee": {
      const choices = assigneeChoices(lookups.members, lookups.teams);
      return (
        <>
          {target}
          {kind}
          <Select
            label={`${name} の担当者`}
            hideLabel
            value={
              a.assignee !== undefined && choices.some((c) => c.key === a.assignee?.id) ? a.assignee.id : undefined
            }
            onValueChange={(id) => {
              const choice = choices.find((c) => c.key === id);
              if (choice !== undefined) onChange({ ...a, assignee: { kind: choice.kind, id } });
            }}
            placeholder="担当者を選ぶ"
            options={choices.map((c) => ({ value: c.key, label: c.label }))}
            error={chooseError(missing, "assignee")}
          />
        </>
      );
    }
    case "post_comment":
      return (
        <>
          {target}
          {kind}
          <div className="min-[840px]:col-span-3">
            <TextArea
              label={`${name} の本文`}
              hideLabel
              rows={3}
              placeholder="コメントの本文"
              error={inputError(missing, "body")}
              value={a.body ?? ""}
              onChange={(e) => onChange({ ...a, body: e.target.value })}
            />
          </div>
        </>
      );
  }
}
