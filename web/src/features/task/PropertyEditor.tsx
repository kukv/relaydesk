import { useState, type KeyboardEvent } from "react";
import { Checkbox } from "../../ui/Checkbox";
import { ColorDot } from "../../ui/ColorDot";
import { cx } from "../../ui/cx";
import { Menu } from "../../ui/Menu";
import { Picker } from "../../ui/Picker";
import { Popover } from "../../ui/Popover";
import { CellButton } from "../../ui/Table";
import { TextField } from "../../ui/TextField";
import { shortDay, todayString } from "../tasks/dates";
import { optionLabel, type Property } from "../tasks/view";
import type { Member } from "../workspace/useMembers";

// カスタムプロパティ 1 つの入力(8 つの型)。値は API の形(TaskPropertyValue.value)で受け、変えたら新しい値か null(消す)を渡す。
// 削除(アーカイブ)された選択肢は今の値としてだけ出し、新しくは選べない。

type Props = {
  property: Property;
  value: unknown;
  onChange: (value: unknown) => void;
  // person 型の候補と、名前の表示に使う
  members: Member[];
};

function isEmpty(value: unknown): boolean {
  return value === null || value === undefined || value === "" || (Array.isArray(value) && value.length === 0);
}

function asArray(value: unknown): string[] {
  return Array.isArray(value) ? value.map(String) : [];
}

function memberName(members: Member[], id: string): string {
  return members.find((m) => m.principal.id === id)?.displayName ?? "不明なメンバー";
}

/** 読み取りの表示とボタンの文字に使う値の文字。値が無ければ「—」。 */
export function propertyText(property: Property, value: unknown, members: Member[]): string {
  if (isEmpty(value)) return property.type === "checkbox" ? "いいえ" : "—";
  switch (property.type) {
    case "single_select":
      return optionLabel(property, value).label;
    case "multi_select":
      return asArray(value)
        .map((v) => optionLabel(property, v).label)
        .join("、");
    case "person":
      return asArray(value)
        .map((id) => memberName(members, id))
        .join("、");
    case "checkbox":
      return value === true ? "はい" : "いいえ";
    case "date":
      return shortDay(String(value), todayString());
    default:
      return String(value);
  }
}

// 文字・数値・URL の入力。入力中の値は手元に持ち(取り直しで消さない)、Enter か離れたときに送る。Esc で元に戻す
function DraftField({
  property,
  value,
  onChange,
  type,
}: {
  property: Property;
  value: unknown;
  onChange: (value: unknown) => void;
  type: "text" | "number" | "url";
}) {
  // null は「サーバの値を出す」
  const [draft, setDraft] = useState<string | null>(null);
  const current = isEmpty(value) ? "" : String(value);

  const commit = () => {
    if (draft === null) return;
    setDraft(null);
    const text = draft.trim();
    if (text === current) return;
    if (text === "") {
      onChange(null);
    } else if (type === "number") {
      const n = Number(text);
      if (Number.isFinite(n)) onChange(n);
    } else {
      onChange(text);
    }
  };

  const onKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    // 変換確定の Enter で送らない(Safari は isComposing が偽で keyCode 229)
    if (e.nativeEvent.isComposing || e.keyCode === 229) return;
    if (e.key === "Enter") {
      e.preventDefault();
      commit();
    } else if (e.key === "Escape") {
      setDraft(null);
    }
  };

  return (
    <TextField
      label={property.name}
      hideLabel
      type={type}
      value={draft ?? current}
      onChange={(e) => setDraft(e.target.value)}
      onBlur={commit}
      onKeyDown={onKeyDown}
      className="h-[26px]"
    />
  );
}

/**
 * 日付の入力。キーボードで年を打つと桁ごとに途中の日付(0002-12-20 など)が届くので、手元に持って Enter か離れたときに送る。
 * 空は null(消す)。取り直しで入力中の値を消さない
 */
export function DateField({
  label,
  value,
  onChange,
  disabled,
}: {
  label: string;
  value: string | undefined;
  onChange: (value: string | null) => void;
  disabled?: boolean;
}) {
  const [draft, setDraft] = useState<string | null>(null);
  const current = value ?? "";
  const commit = () => {
    if (draft === null) return;
    setDraft(null);
    if (draft !== current) onChange(draft === "" ? null : draft);
  };
  return (
    <TextField
      label={label}
      hideLabel
      type="date"
      disabled={disabled}
      value={draft ?? current}
      onChange={(e) => setDraft(e.target.value)}
      onBlur={commit}
      onKeyDown={(e) => {
        if (e.nativeEvent.isComposing || e.keyCode === 229) return;
        if (e.key === "Enter") {
          e.preventDefault();
          commit();
        } else if (e.key === "Escape") {
          setDraft(null);
        }
      }}
      className="h-[26px]"
    />
  );
}

// 複数選択・人の Picker。開いている間は選んだ値を手元に持ち、選ぶたびに全体を送る。
// removeOnly の項目(削除された選択肢)は選んだ状態でだけ出し、外したら候補から消す(新しくは選べない)
function MultiPicker({
  items,
  initial,
  onChange,
  placeholder,
  removeOnly = [],
}: {
  items: { key: string; label: string; color?: string }[];
  initial: string[];
  onChange: (keys: string[]) => void;
  placeholder: string;
  removeOnly?: string[];
}) {
  const [keys, setKeys] = useState(initial);
  return (
    <Picker
      items={items.filter((i) => !removeOnly.includes(i.key) || keys.includes(i.key))}
      getKey={(i) => i.key}
      getLabel={(i) => i.label}
      renderItem={(i) => (
        <>
          {i.color && <ColorDot color={i.color} />}
          {i.label}
        </>
      )}
      selected={keys}
      multiple
      onChange={(next) => {
        setKeys(next);
        onChange(next);
      }}
      placeholder={placeholder}
    />
  );
}

export function PropertyEditor({ property, value, onChange, members }: Props) {
  const text = propertyText(property, value, members);
  const trigger = (
    <CellButton aria-label={`${property.name}: ${text}`} className="w-full">
      {property.type === "single_select" && !isEmpty(value) && optionLabel(property, value).color && (
        <ColorDot color={optionLabel(property, value).color ?? ""} />
      )}
      <span
        className={cx(
          "truncate",
          (isEmpty(value) || (property.type === "single_select" && optionLabel(property, value).deleted)) &&
            "text-ink-sub",
        )}
      >
        {text}
      </span>
    </CellButton>
  );

  switch (property.type) {
    case "text":
    case "url":
    case "number":
      return <DraftField property={property} value={value} onChange={onChange} type={property.type} />;
    case "date":
      return <DateField label={property.name} value={isEmpty(value) ? undefined : String(value)} onChange={onChange} />;
    case "checkbox":
      return <Checkbox label={property.name} hideLabel checked={value === true} onCheckedChange={onChange} />;
    case "single_select": {
      // アーカイブした選択肢は出さない(今の値がそれなら、ボタンに「削除された選択肢」と出るだけ)
      const items = property.options
        .filter((o) => !o.archived)
        .map((o) => ({
          key: o.id,
          label: o.name,
          icon: <ColorDot color={o.color} />,
          checked: value === o.id,
          onSelect: () => {
            if (value !== o.id) onChange(o.id);
          },
        }));
      return (
        <Menu
          trigger={trigger}
          items={[
            ...items,
            {
              key: "none",
              label: "未設定",
              checked: isEmpty(value),
              onSelect: () => {
                if (!isEmpty(value)) onChange(null);
              },
            },
          ]}
        />
      );
    }
    case "multi_select": {
      const live = property.options.filter((o) => !o.archived);
      // 今の値のうち、削除(アーカイブ)された・見つからない選択肢。外すことだけできる
      const deleted = asArray(value).filter((v) => !live.some((o) => o.id === v));
      return (
        <Popover label={property.name} trigger={trigger}>
          <MultiPicker
            items={[
              ...live.map((o) => ({ key: o.id, label: o.name, color: o.color })),
              ...deleted.map((id) => ({ key: id, label: "削除された選択肢" })),
            ]}
            removeOnly={deleted}
            initial={asArray(value)}
            onChange={(keys) => onChange(keys.length > 0 ? keys : null)}
            placeholder={`${property.name}を探す…`}
          />
        </Popover>
      );
    }
    case "person": {
      // サービスアカウントは人のプロパティの値に選ばせない(今の値に入っていれば、外れた人と同じく外すことだけできる)
      const people = members.filter((m) => m.principal.kind === "user" && !m.serviceAccount);
      // 今の値のうち、ワークスペースを外れた人。外すことだけできる(複数選択の削除された選択肢と同じ)
      const gone = asArray(value).filter((id) => !people.some((m) => m.principal.id === id));
      return (
        <Popover label={property.name} trigger={trigger}>
          <MultiPicker
            items={[
              ...people.map((m) => ({ key: m.principal.id, label: m.displayName })),
              ...gone.map((id) => ({ key: id, label: memberName(members, id) })),
            ]}
            removeOnly={gone}
            initial={asArray(value)}
            onChange={(keys) => onChange(keys.length > 0 ? keys : null)}
            placeholder="メンバーを探す…"
          />
        </Popover>
      );
    }
  }
}
