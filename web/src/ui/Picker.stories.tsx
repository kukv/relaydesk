import type { Meta, StoryObj } from "@storybook/react-vite";
import { type ReactNode, useState } from "react";
import { Avatar } from "./Avatar";
import { ColorDot } from "./ColorDot";
import { Picker } from "./Picker";

const meta: Meta = { title: "ui/Picker" };
export default meta;

const statuses = [
  { id: "todo", name: "ToDo", color: "#64748B" },
  { id: "doing", name: "実装中", color: "#2563EB" },
  { id: "review", name: "レビュー待ち", color: "#D97706" },
  { id: "done", name: "完了", color: "#16A34A" },
];

const people = [
  { id: "u1", name: "田中" },
  { id: "u2", name: "佐藤" },
  { id: "u3", name: "田村" },
  { id: "u4", name: "鈴木" },
];

function Frame({ children }: { children: ReactNode }) {
  return <div className="m-6 w-60 rounded-card border border-line bg-surface p-1 shadow-menu">{children}</div>;
}

function Single() {
  const [selected, setSelected] = useState(["doing"]);
  return (
    <Frame>
      <Picker
        items={statuses}
        getKey={(s) => s.id}
        getLabel={(s) => s.name}
        renderItem={(s) => (
          <>
            <ColorDot color={s.color} />
            {s.name}
          </>
        )}
        selected={selected}
        onChange={setSelected}
        placeholder="ステータスを変更…"
      />
    </Frame>
  );
}

function Multiple() {
  const [selected, setSelected] = useState(["u1", "u3"]);
  return (
    <Frame>
      <Picker
        items={people}
        getKey={(p) => p.id}
        getLabel={(p) => p.name}
        renderItem={(p) => (
          <>
            <Avatar kind="user" name={p.name} size="sm" />
            {p.name}
          </>
        )}
        selected={selected}
        multiple
        onChange={setSelected}
        placeholder="担当者を探す…"
      />
    </Frame>
  );
}

export const ひとつ選ぶ: StoryObj = { render: () => <Single /> };
export const 複数選ぶ: StoryObj = { render: () => <Multiple /> };

// 検索欄を出さず、外の入力欄の文字(@ の後)で絞る形(コメントのメンションの候補)
function OuterQuery() {
  const [query, setQuery] = useState("田");
  return (
    <div className="m-6 flex w-60 flex-col gap-2">
      <input
        aria-label="絞り込みの文字"
        value={query}
        onChange={(e) => setQuery(e.target.value)}
        className="rounded-control border border-line bg-surface px-2 py-1 text-ui text-ink"
      />
      <Frame>
        <Picker
          items={people}
          query={query}
          getKey={(p) => p.id}
          getLabel={(p) => p.name}
          selected={[]}
          onChange={() => {}}
          placeholder="メンション候補"
        />
      </Frame>
    </div>
  );
}

export const 外の文字で絞る: StoryObj = { render: () => <OuterQuery /> };
