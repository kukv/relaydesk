import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { Button } from "./Button";
import { ColorDot } from "./ColorDot";
import { Picker } from "./Picker";
import { Popover } from "./Popover";

const meta: Meta<typeof Popover> = { title: "ui/Popover", component: Popover };
export default meta;

const labels = [
  { id: "l1", name: "backend", color: "#2563EB" },
  { id: "l2", name: "frontend", color: "#16A34A" },
  { id: "l3", name: "バグ", color: "#DC2626" },
];

function Demo() {
  const [open, setOpen] = useState(true);
  const [selected, setSelected] = useState<string[]>(["l1"]);
  return (
    <div className="h-72 p-6">
      <Popover label="ラベル" open={open} onOpenChange={setOpen} trigger={<Button variant="secondary">ラベル</Button>}>
        <Picker
          items={labels}
          getKey={(l) => l.id}
          getLabel={(l) => l.name}
          renderItem={(l) => (
            <>
              <ColorDot color={l.color} />
              {l.name}
            </>
          )}
          selected={selected}
          multiple
          onChange={setSelected}
          placeholder="ラベルを探す…"
        />
      </Popover>
    </div>
  );
}

export const 選択リスト: StoryObj<typeof Popover> = { render: () => <Demo /> };

// trigger の代わりに位置の目印を渡す形。フォーカスは入力欄に残る(コメントのメンションの候補)
function Anchored() {
  return (
    <div className="h-72 p-6">
      <div className="relative w-80">
        <textarea
          aria-label="コメント"
          defaultValue="確認お願いします @"
          rows={3}
          className="w-full rounded-control border border-line bg-surface p-2 text-sm text-ink"
        />
        <Popover
          label="メンション候補"
          open
          anchor={<span aria-hidden="true" className="absolute w-0" style={{ top: 8, left: 130, height: 24 }} />}
        >
          <Picker
            items={labels}
            query=""
            getKey={(l) => l.id}
            getLabel={(l) => l.name}
            selected={[]}
            onChange={() => {}}
            placeholder="メンション候補"
          />
        </Popover>
      </div>
    </div>
  );
}

export const 位置を指定して出す: StoryObj<typeof Popover> = { render: () => <Anchored /> };
