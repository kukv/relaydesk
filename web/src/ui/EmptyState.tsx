import type { ReactNode } from "react";

export function EmptyState({
  icon,
  title,
  description,
  action,
}: {
  icon?: ReactNode;
  title: string;
  description?: string;
  action?: ReactNode;
}) {
  return (
    <div className="flex flex-col items-center gap-2 rounded-card border border-dashed border-line p-6 text-center">
      {icon && <span className="text-ink-sub">{icon}</span>}
      <p className="m-0 font-semibold text-ink">{title}</p>
      {description !== undefined && <p className="m-0 text-xs text-ink-sub">{description}</p>}
      {action}
    </div>
  );
}
