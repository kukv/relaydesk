import { useApp } from "../../app/AppProviders";
import { Button } from "../../ui/Button";

export function WelcomePage() {
  const { auth } = useApp();
  return (
    <main className="flex min-h-svh flex-col items-center justify-center gap-4 bg-ground p-4 text-ink">
      <h1 className="m-0 text-2xl font-semibold">relaydesk</h1>
      <p className="m-0 text-ui text-ink-sub">チームのタスクとやりとりをまとめて管理します</p>
      <Button variant="primary" onClick={() => void auth.signIn()}>
        サインイン
      </Button>
    </main>
  );
}
