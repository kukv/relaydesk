import type { Meta, StoryObj } from "@storybook/react-vite";
import { ColorDot } from "./ColorDot";
import { CellButton, Table, Td, Th } from "./Table";

const meta: Meta<typeof Table> = { title: "ui/Table", component: Table };
export default meta;

export const Default: StoryObj<typeof Table> = {
  render: () => (
    <div className="p-6">
      <div className="overflow-hidden rounded-card border border-line bg-surface">
        <Table>
          <thead>
            <tr>
              <Th className="w-24">ID</Th>
              <Th>タイトル</Th>
              <Th className="w-36">ステータス</Th>
            </tr>
          </thead>
          <tbody>
            <tr>
              <Td className="text-ink-sub tabular-nums">WEB-2</Td>
              <Td>タスクの一覧を作る</Td>
              <Td>
                <CellButton aria-label="ステータス: 実装中">
                  <ColorDot color="#2563eb" />
                  実装中
                </CellButton>
              </Td>
            </tr>
            <tr>
              <Td className="text-ink-sub tabular-nums">WEB-3</Td>
              <Td>一覧の絞り込みを足す</Td>
              <Td>
                <span className="flex items-center gap-1.5">
                  <ColorDot color="#64748b" />
                  ToDo
                </span>
              </Td>
            </tr>
          </tbody>
        </Table>
      </div>
    </div>
  ),
};
