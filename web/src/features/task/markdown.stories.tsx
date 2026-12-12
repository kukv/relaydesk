import type { Meta, StoryObj } from "@storybook/react-vite";
import { projectRoutes } from "../../testing/projectRoutes";
import { sampleMembers, sampleTeams, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { Markdown } from "./markdown";

const source = [
  "# 見出し",
  "",
  `本文の段落。<@user:${sampleMembers[1].principal.id}> と <@team:${sampleTeams[0].id}> へ。知らない相手は <@agent:00000000-0000-4000-8000-00000000ffff>。`,
  "",
  "`<@user:...>` のようにコードの中はそのまま。**太字** と [リンク](https://example.com)。",
  "",
  "- [x] 済んだこと",
  "- [ ] まだのこと",
  "",
  "1. 番号付き",
  "2. 二つめ",
  "",
  "> 引用",
  "",
  "| 項目 | 値 |",
  "| --- | --- |",
  "| 見積もり | 5 |",
  "",
  "```",
  "const x = 1;",
  "```",
  "",
  "[仕様.pdf](attachment:a1) ![画面](attachment:a2)",
  "",
  '<script>alert("x")</script> の HTML は描かない',
].join("\n");

const meta: Meta<typeof Markdown> = {
  title: "features/Markdown",
  component: Markdown,
  args: { workspaceId: sampleWorkspace.id, source },
  decorators: [withApi(projectRoutes()), (Story) => <div className="max-w-2xl bg-surface p-6">{Story()}</div>],
};
export default meta;

export const 通常: StoryObj<typeof Markdown> = {};
