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
