import type { Meta, StoryObj } from "@storybook/react-vite";
import { ApiError } from "../../api/client";
import { pendingRoute, type FakeRoute, type FakeRoutes } from "../../testing/fakeApi";
import { githubRoutes } from "../../testing/githubRoutes";
import { withApi } from "../../testing/StoryProviders";
import { GithubAppCreatedPage } from "./GithubAppCreatedPage";

const meta: Meta<typeof GithubAppCreatedPage> = {
  title: "features/GithubAppCreatedPage",
  component: GithubAppCreatedPage,
  args: { code: "story", state: "story", onDone: () => {}, onBack: () => {} },
};
export default meta;

type Story = StoryObj<typeof GithubAppCreatedPage>;

function withConversion(route: FakeRoute): FakeRoutes {
  const { routes } = githubRoutes();
  return { ...routes, POST: { ...routes.POST, "/api/github/app-manifests/conversions": route } };
}

const reject = (status: number): FakeRoute => () => Promise.reject(new ApiError(status, "error", "failed"));

export const 登録中: Story = { decorators: [withApi(withConversion(pendingRoute))] };
export const 期限切れ400: Story = { decorators: [withApi(withConversion(reject(400)))] };
export const 権限なし403: Story = { decorators: [withApi(withConversion(reject(403)))] };
export const 登録済み409: Story = { decorators: [withApi(withConversion(reject(409)))] };
export const 失敗500: Story = { decorators: [withApi(withConversion(reject(500)))] };
export const codeなし: Story = { args: { code: undefined }, decorators: [withApi(githubRoutes().routes)] };
export const スマホ: Story = {
  globals: { viewport: { value: "mobile", isRotated: false } },
  decorators: [withApi(withConversion(reject(400)))],
};
