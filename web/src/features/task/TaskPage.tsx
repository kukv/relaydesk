// 仮の画面。後続のタスクで本物に差し替える(経路は app/router.tsx)
export function TaskPage({ taskKey }: { taskKey: string }) {
  return (
    <div className="p-6">
      <h1 className="m-0 text-lg font-semibold">タスク {taskKey}</h1>
    </div>
  );
}
