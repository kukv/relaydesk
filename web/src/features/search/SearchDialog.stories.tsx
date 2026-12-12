import type { Meta, StoryObj } from "@storybook/react-vite";
import { failingRoute } from "../../testing/fakeApi";
import { sampleWorkspace } from "../../testing/samples";
import { searchRoutes } from "../../testing/searchRoutes";
import { withApi } from "../../testing/StoryProviders";
import { SearchDialog } from "./SearchDialog";

// 開いた状態で描く。検索欄に何か打つと結果が出る(偽の API はキーワードによらず「添付」の結果を返す)
const meta: Meta<typeof SearchDialog> = {
  title: "features/SearchDialog",
  component: SearchDialog,
  args: { workspaceId: sampleWorkspace.id, open: true, onOpenChange: () => {}, onNavigate: () => {} },
};
export default meta;

type Story = StoryObj<typeof SearchDialog>;

export const 通常: Story = { decorators: [withApi(searchRoutes())] };

export const 空: Story = { decorators: [withApi(searchRoutes({ result: { tasks: [], comments: [] } }))] };

export const 読み込み失敗: Story = { decorators: [withApi(searchRoutes({ search: failingRoute }))] };

export const スマホ: Story = {
  globals: { viewport: { value: "mobile", isRotated: false } },
  decorators: [withApi(searchRoutes())],
};
