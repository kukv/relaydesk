import type { components } from "../api/schema.gen";
import type { FakeRoute, FakeRoutes } from "./fakeApi";
import { sampleProject } from "./samples";
import { sampleOpsProject } from "./myTasksRoutes";

type Schemas = components["schemas"];

const hit = (n: number, projectId: string, key: string, title: string): Schemas["SearchTaskHit"] => ({
  id: `00000000-0000-4000-8000-0000000003${String(n).padStart(2, "0")}`,
  projectId,
  key,
  title,
  updatedAt: "2026-12-10T09:00:00Z",
});

/** 「添付」の検索結果(見本 A-search)。OPS-3 は本文で一致したのでタイトルに「添付」を含まない。 */
export const sampleSearchResult: Schemas["SearchResult"] = {
  tasks: [
    hit(1, sampleProject.id, "WEB-7", "添付ファイルのプレビュー"),
    hit(2, sampleProject.id, "WEB-8", "添付の保存先を S3 互換ストレージにする"),
    hit(3, sampleOpsProject.id, "OPS-3", "ストレージの容量を見直す"),
  ],
  comments: [
    {
      id: "00000000-0000-4000-8000-000000000401",
      taskId: "00000000-0000-4000-8000-000000000301",
      taskKey: "WEB-7",
      taskTitle: "添付ファイルのプレビュー",
      excerpt: "…画像と PDF は添付の一覧から開かずに確認したい…",
      createdAt: "2026-12-10T10:00:00Z",
    },
  ],
};

// 検索ダイアログの Story・テスト用の偽の API。結果はキーワードによらず同じ(一致はサーバが決める)
export function searchRoutes(opts: { result?: Schemas["SearchResult"]; search?: FakeRoute } = {}): FakeRoutes {
  return {
    GET: {
      "/api/workspaces/{workspaceId}/projects": () => ({ data: [sampleProject, sampleOpsProject] }),
      "/api/workspaces/{workspaceId}/search": opts.search ?? (() => ({ data: opts.result ?? sampleSearchResult })),
    },
  };
}
