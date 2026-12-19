import type { Meta, StoryObj } from "@storybook/react-vite";
import { ApiError } from "../../api/client";
import { failingRoute, pendingRoute } from "../../testing/fakeApi";
import { withApi } from "../../testing/StoryProviders";
import { OAuthConsentPage } from "./OAuthConsentPage";

const path = "/api/oauth/requests/{requestId}";

const meta: Meta<typeof OAuthConsentPage> = {
  title: "features/OAuthConsentPage",
  component: OAuthConsentPage,
  args: { requestId: "00000000-0000-4000-8000-000000000f01", onRedirect: () => {} },
};
export default meta;

type Story = StoryObj<typeof OAuthConsentPage>;

export const Default: Story = {
  decorators: [
    withApi({
      GET: {
        [path]: () => ({
          data: { id: "00000000-0000-4000-8000-000000000f01", clientName: "Claude Code", redirectHost: "localhost:53682", destination: "local" },
        }),
      },
    }),
  ],
};

// 期限切れ・処理済み(サーバは 404)
export const Expired: Story = {
  decorators: [
    withApi({
      GET: {
        [path]: () => {
          throw new ApiError(404, "not_found", "not found");
        },
      },
    }),
  ],
};

export const Loading: Story = {
  decorators: [withApi({ GET: { [path]: pendingRoute } })],
};

export const Failed: Story = {
  decorators: [withApi({ GET: { [path]: failingRoute } })],
};
