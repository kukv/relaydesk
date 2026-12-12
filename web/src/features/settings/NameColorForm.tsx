import { useState } from "react";
import { Button } from "../../ui/Button";
import { TextField } from "../../ui/TextField";
import { ColorChoices } from "./ColorChoices";

/** 行の中で名前と色を入れる(ステータス・ラベルの追加と編集)。今の色が 16 色に無ければ「今の色」を先頭に出す。 */
export function NameColorForm({
  nameLabel,
  initialName,
  initialColor,
  pending,
  onSubmit,
  onCancel,
}: {
  nameLabel: string;
  initialName: string;
  initialColor: string;
  pending: boolean;
  onSubmit: (name: string, color: string) => void;
  onCancel: () => void;
}) {
  const [name, setName] = useState(initialName);
  const [color, setColor] = useState(initialColor);
  const ready = name.trim() !== "";
  return (
    <form
      className="flex min-w-0 flex-1 flex-col gap-2 py-1"
      onSubmit={(e) => {
        e.preventDefault();
        if (ready && !pending) onSubmit(name.trim(), color);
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
    </form>
  );
}
