import { useState } from "react";
import { Button } from "../../ui/Button";
import { Checkbox } from "../../ui/Checkbox";
import { TextField } from "../../ui/TextField";
import { ColorChoices } from "./ColorChoices";

/**
 * 行の中で名前と色を入れる(ステータス・ラベルの追加と編集)。今の色が 16 色に無ければ「今の色」を先頭に出す。
 * duplicate を渡したときだけ「重複扱い」の切り替えを色の下に出す(渡さないときは onSubmit の第 3 引数は false)。
 */
export function NameColorForm({
  nameLabel,
  initialName,
  initialColor,
  duplicate,
  pending,
  onSubmit,
  onCancel,
}: {
  nameLabel: string;
  initialName: string;
  initialColor: string;
  duplicate?: boolean;
  pending: boolean;
  onSubmit: (name: string, color: string, duplicate: boolean) => void;
  onCancel: () => void;
}) {
  const [name, setName] = useState(initialName);
  const [color, setColor] = useState(initialColor);
  const [dup, setDup] = useState(duplicate ?? false);
  const ready = name.trim() !== "";
  return (
    <form
      className="flex min-w-0 flex-1 flex-col gap-2 py-1"
      onSubmit={(e) => {
        e.preventDefault();
        if (ready && !pending) onSubmit(name.trim(), color, dup);
      }}
    >
      <div className="flex items-end gap-2">
        <div className="min-w-0 flex-1">
          <TextField label={nameLabel} hideLabel value={name} onChange={(e) => setName(e.target.value)} autoFocus required />
        </div>
        <Button variant="secondary" size="sm" onClick={onCancel}>
          キャンセル
        </Button>
        <Button variant="primary" size="sm" type="submit" disabled={!ready} loading={pending}>
          保存
        </Button>
      </div>
      <ColorChoices value={color} onChange={setColor} />
      {duplicate !== undefined && <Checkbox checked={dup} onCheckedChange={setDup} label="重複扱い" />}
    </form>
  );
}
