import type { Meta, StoryObj } from "@storybook/react-vite";
import { ColorDot } from "./ColorDot";
import { Button } from "./Button";
import { RowItem, RowList, SettingsNav, SettingsSection, SortHandle } from "./Settings";

const meta: Meta<typeof SettingsSection> = { title: "ui/Settings", component: SettingsSection };
export default meta;

export const 節と行: StoryObj<typeof SettingsSection> = {
  render: () => (
    <div className="max-w-xl p-6">
      <SettingsSection
        title="ラベル"
        description="ワークスペースのすべてのプロジェクトのタスクに付けられます"
        action={<Button variant="secondary" size="sm">ラベルを追加</Button>}
      >
        <RowList label="ラベルの一覧">
          <RowItem>
            <SortHandle label="バグ を並べ替え" />
            <ColorDot color="#dc2626" />
            <span className="flex-1">バグ</span>
          </RowItem>
          <RowItem dragging>
            <SortHandle label="UI を並べ替え" />
            <ColorDot color="#2563eb" />
            <span className="flex-1">UI(掴んでいる)</span>
          </RowItem>
        </RowList>
      </SettingsSection>
    </div>
  ),
};

export const 項目のメニュー: StoryObj<typeof SettingsNav> = {
  render: () => (
    <div className="p-6">
      <SettingsNav
        label="設定の項目"
        value="statuses"
        items={[
          { value: "general", label: "一般", href: "#general" },
          { value: "statuses", label: "ステータス", href: "#statuses" },
          { value: "github", label: "GitHub 連携", href: "#github", note: "2 段目" },
        ]}
      />
    </div>
  ),
};
