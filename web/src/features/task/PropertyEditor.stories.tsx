import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { sampleMembers, sampleProperties } from "../../testing/samples";
import type { Property } from "../tasks/view";
import { PropertyEditor } from "./PropertyEditor";

const [priority] = sampleProperties;
const base = { position: 0, archived: false, projectOnly: false, options: [] };
const properties: { property: Property; value: unknown }[] = [
  { property: { ...base, id: "text", name: "リリース先", type: "text" }, value: "v0.1" },
  { property: { ...base, id: "number", name: "見積もり", type: "number" }, value: 5 },
  { property: { ...base, id: "date", name: "公開日", type: "date" }, value: "2026-12-24" },
  { property: priority, value: priority.options[0].id },
  // 削除(アーカイブ)された選択肢を今の値に持つ
  { property: { ...priority, id: "archived-option", name: "優先度(旧)" }, value: priority.options[3].id },
  {
    property: { ...priority, id: "multi", name: "対象", type: "multi_select" },
    value: [priority.options[0].id, priority.options[1].id],
  },
  { property: { ...base, id: "person", name: "レビュー担当", type: "person" }, value: [sampleMembers[1].principal.id] },
  { property: { ...base, id: "url", name: "デザイン", type: "url" }, value: "" },
  { property: { ...base, id: "checkbox", name: "要確認", type: "checkbox" }, value: true },
];

function Demo() {
  const [values, setValues] = useState(() => properties.map((p) => p.value));
  return (
    <dl className="m-0 grid w-80 grid-cols-[88px_minmax(0,1fr)] items-center gap-x-2 gap-y-1 bg-surface p-5 text-ui">
      {properties.map(({ property }, i) => (
        <div key={property.id} className="contents">
          <dt className="text-xs text-ink-sub">{property.name}</dt>
          <dd className="m-0 min-w-0 px-1.5">
            <PropertyEditor
              property={property}
              value={values[i]}
              members={sampleMembers}
              onChange={(v) => setValues((prev) => prev.map((x, j) => (j === i ? v : x)))}
            />
          </dd>
        </div>
      ))}
    </dl>
  );
}

const meta: Meta<typeof Demo> = { title: "features/PropertyEditor", component: Demo };
export default meta;

// 8 つの型。「優先度(旧)」は削除された選択肢を今の値に持つ(メニューには出ない)
export const 通常: StoryObj<typeof Demo> = {};
