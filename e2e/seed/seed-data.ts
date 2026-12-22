// テストデータ(seed.sql)の名前。作成の手順(make-seed.spec.ts)とテストが共有する。
// テストデータでは alice と bob がこのワークスペースのメンバーで、タスクにはラベル・担当(bob)・コメント(alice)が付いている。
// 添付は入れない(実体が Garage にあり、E2E では毎回空になるため)。
export const seed = {
  workspace: "既存のワークスペース",
  project: "既存のプロジェクト",
  task: { title: "既存のタスク", comment: "既存のコメント" },
  label: "既存のラベル",
} as const;
