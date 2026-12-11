// 仮の画面。後続のタスクで本物に差し替える(経路は app/router.tsx)
export function SettingsLayout({ section }: { section: string }) {
  return (
    <div className="p-6">
      <h1 className="m-0 text-lg font-semibold">設定</h1>
      <p className="m-0 text-ui text-ink-sub">{section}</p>
    </div>
  );
}
