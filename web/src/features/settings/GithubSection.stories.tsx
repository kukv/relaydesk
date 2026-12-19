import type { Meta, StoryObj } from "@storybook/react-vite";
import { userEvent, within } from "storybook/test";
import { failingRoute, pendingRoute, type FakeRoute, type FakeRoutes } from "../../testing/fakeApi";
import { githubRoutes, sampleReviewApps, sampleReviewerApp } from "../../testing/githubRoutes";
import { sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { GithubSection } from "./GithubSection";

const meta: Meta<typeof GithubSection> = {
  title: "features/GithubSection",
  component: GithubSection,
  // GitHub へ移らないよう、Manifest の送信は何もしない
  args: { workspaceId: sampleWorkspace.id, submitManifest: () => {} },
};
export default meta;

type Story = StoryObj<typeof GithubSection>;

function withIntegration(route: FakeRoute): FakeRoutes {
  const { routes } = githubRoutes();
  return { ...routes, GET: { ...routes.GET, "/api/workspaces/{workspaceId}/github": route } };
}

// App があるとき: App の名前・持ち主・インストールの一覧と、管理者の操作(組織に入れる・登録を消す)
export const 通常: Story = { decorators: [withApi(githubRoutes().routes)] };
export const 管理者でない: Story = { decorators: [withApi(githubRoutes({ canManage: false }).routes)] };
// App が無いとき: 管理者は作成のフォーム
export const Appなし: Story = { decorators: [withApi(githubRoutes({ app: null }).routes)] };
export const Appなし_スマホ: Story = {
  globals: { viewport: { value: "mobile", isRotated: false } },
  decorators: [withApi(githubRoutes({ app: null }).routes)],
};
export const Appなし_管理者でない: Story = {
  decorators: [withApi(githubRoutes({ app: null, canManage: false }).routes)],
};
export const スマホ: Story = {
  globals: { viewport: { value: "mobile", isRotated: false } },
  decorators: [withApi(githubRoutes().routes)],
};
export const 空: Story = { decorators: [withApi(githubRoutes({ installations: [] }).routes)] };
// レビュー用の App とレビューを読む App を並べる
export const レビュー用のAppあり: Story = {
  decorators: [withApi(githubRoutes({ reviewerApp: sampleReviewerApp, reviewApps: sampleReviewApps }).routes)],
};
// 実装用の登録を消して、レビュー用の登録だけが残っている
export const レビュー用のAppだけ: Story = {
  decorators: [withApi(githubRoutes({ app: null, reviewerApp: sampleReviewerApp }).routes)],
};
// レビューを読む App。長い名前は省いて「外す」を残す
export const 許可したAppあり: Story = {
  decorators: [
    withApi(
      githubRoutes({ reviewApps: [...sampleReviewApps, { userId: 1002, slug: "a-very-long-review-app-name-".repeat(5) }] })
        .routes,
    ),
  ],
};
export const 許可したAppあり_スマホ: Story = { ...許可したAppあり, globals: スマホ.globals };
export const 許可したApp空: Story = { decorators: [withApi(githubRoutes({ reviewApps: [] }).routes)] };
export const 許可したApp_メンバー: Story = {
  decorators: [withApi(githubRoutes({ reviewApps: sampleReviewApps, canManage: false }).routes)],
};
// App が無いとき、管理者が「既存の App を使う」に切り替えた(App ID と .pem の欄、注意書き)
export const 既存のAppを使う: Story = {
  decorators: [withApi(githubRoutes({ app: null }).routes)],
  play: async ({ canvasElement }) => {
    await userEvent.click(await within(canvasElement).findByRole("radio", { name: "既存の App を使う" }));
  },
};
export const 既存のAppを使う_スマホ: Story = { ...既存のAppを使う, globals: スマホ.globals };
// 「鍵を入れ替える」のダイアログ(鍵の作り方の案内と .pem の欄)。ダイアログは body の下に描かれる
export const 鍵を入れ替える: Story = {
  decorators: [withApi(githubRoutes().routes)],
  play: async ({ canvasElement }) => {
    const section = await within(canvasElement).findByRole("region", { name: "GitHub 連携" });
    await userEvent.click(within(section).getByRole("button", { name: "鍵を入れ替える" }));
  },
};
// 入れ替えた後の、古い鍵を消す案内
export const 鍵を入れ替えた後: Story = {
  decorators: [withApi(githubRoutes().routes)],
  play: async (context) => {
    await 鍵を入れ替える.play?.(context);
    const dialog = within(within(context.canvasElement.ownerDocument.body).getByRole("dialog"));
    await userEvent.upload(dialog.getByLabelText("秘密鍵"), new File(["-----BEGIN RSA PRIVATE KEY-----"], "your-app.pem"));
    await userEvent.click(dialog.getByRole("button", { name: "入れ替える" }));
  },
};
export const 無効: Story = { decorators: [withApi(githubRoutes({ enabled: false }).routes)] };
export const 読み込み中: Story = { decorators: [withApi(withIntegration(pendingRoute))] };
export const 読み込み失敗: Story = { decorators: [withApi(withIntegration(failingRoute))] };
