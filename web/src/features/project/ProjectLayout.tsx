// 仮の画面。後続のタスクで本物に差し替える(経路は app/router.tsx)
export function ProjectLayout({ projectId, tab }: { projectId: string; tab: string }) {
  return (
    <div className="p-6">
      <h1 className="m-0 text-lg font-semibold">プロジェクト {projectId}</h1>
      <p className="m-0 text-ui text-ink-sub">{tab}</p>
    </div>
  );
}
