import { Button } from "./Button";

export function ErrorState({
  message,
  onRetry,
  retrying = false,
}: {
  message: string;
  onRetry: () => void;
  retrying?: boolean;
}) {
  return (
    <div role="alert" className="flex flex-col items-center gap-3 p-6 text-center">
      <p className="m-0 text-ink">{message}</p>
      <Button variant="secondary" size="sm" loading={retrying} onClick={onRetry}>
        再試行
      </Button>
    </div>
  );
}
