import { Button } from "../../ui/Button";

/** システム管理者に無効にされた利用者への案内。サインアウトだけができる。 */
export function AccountDisabledPage({ onSignOut }: { onSignOut: () => void }) {
  return (
    <main className="flex min-h-svh flex-col items-center justify-center gap-4 bg-ground p-4 text-center text-ink">
      <h1 className="m-0 text-2xl font-semibold">relaydesk</h1>
      <p role="alert" className="m-0 text-ui text-ink-sub">
        このアカウントは無効です。管理者に連絡してください
      </p>
      <Button variant="secondary" onClick={onSignOut}>
        サインアウト
      </Button>
    </main>
  );
}
