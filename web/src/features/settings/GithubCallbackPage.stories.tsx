import type { Meta, StoryObj } from "@storybook/react-vite";
import { ApiError } from "../../api/client";
import { pendingRoute, type FakeRoute, type FakeRoutes } from "../../testing/fakeApi";
import { githubRoutes, sampleCandidates } from "../../testing/githubRoutes";
import { withApi } from "../../testing/StoryProviders";
import { GithubCallbackPage } from "./GithubCallbackPage";

const meta: Meta<typeof GithubCallbackPage> = {
  title: "features/GithubCallbackPage",
  component: GithubCallbackPage,
  args: { code: "story", onBound: () => {}, onBack: () => {} },
};
export default meta;

type Story = StoryObj<typeof GithubCallbackPage>;

function withPost(path: string, route: FakeRoute): FakeRoutes {
  const { routes } = githubRoutes();
  return { ...routes, POST: { ...routes.POST, [path]: route } };
}

const reject = (status: number): FakeRoute => () => Promise.reject(new ApiError(status, "error", "failed"));

export const 候補: Story = { decorators: [withApi(githubRoutes().routes)] };
// インストールした直後: 戻りの installation_id の候補を先頭に強調する
export const インストールした直後: Story = {
  args: { installationId: "7" },
  decorators: [withApi(githubRoutes().routes)],
};
export const 候補なし: Story = { decorators: [withApi(githubRoutes({ candidates: [] }).routes)] };
// どれも結ばれていてつなげない: 一覧の下の「ワークスペースへ戻る」で戻る
export const どれもつなげない: Story = {
  decorators: [
    withApi(githubRoutes({ candidates: sampleCandidates.filter((c) => c.boundHere || c.boundElsewhere) }).routes),
  ],
};
export const 確かめ中: Story = { decorators: [withApi(withPost("/api/github/oauth", pendingRoute))] };
export const 始めた操作が無い: Story = { decorators: [withApi(withPost("/api/github/oauth", reject(400)))] };
export const codeなし: Story = { args: { code: undefined }, decorators: [withApi(githubRoutes().routes)] };
// 「つなぐ」を押すと 409 の文が出る
export const つなぐと409: Story = {
  decorators: [withApi(withPost("/api/github/installations", reject(409)))],
};
