import type { components } from "../api/schema.gen";

type StatusCategory = components["schemas"]["StatusCategory"];

const names: Record<StatusCategory, string> = {
  backlog: "Backlog",
  not_started: "ToDo",
  in_progress: "In Progress",
  on_hold: "On Hold",
  in_review: "In Review",
  done: "Done",
  canceled: "Cancel",
};

// 分類ごとの形(§5.2)。色はワークスペースのステータスの色で、形で分類を見分けられる
function Shape({ category, color }: { category: StatusCategory; color: string }) {
  switch (category) {
    case "backlog":
      return <circle cx="8" cy="8" r="6" fill="none" stroke={color} strokeWidth="2" strokeDasharray="2.5 2" />;
    case "not_started":
      return <circle cx="8" cy="8" r="6" fill="none" stroke={color} strokeWidth="2" />;
    case "in_progress":
      return (
        <>
          <circle cx="8" cy="8" r="6" fill="none" stroke={color} strokeWidth="2" />
          <path d="M8 2a6 6 0 0 1 0 12z" fill={color} />
        </>
      );
    case "on_hold":
      return (
        <>
          <circle cx="8" cy="8" r="6" fill="none" stroke={color} strokeWidth="2" />
          <path d="M6.3 5.5v5M9.7 5.5v5" stroke={color} strokeWidth="1.8" strokeLinecap="round" />
        </>
      );
    case "in_review":
      return (
        <>
          <circle cx="8" cy="8" r="6" fill="none" stroke={color} strokeWidth="2" />
          <path d="M8 2a6 6 0 1 1-6 6h6z" fill={color} />
        </>
      );
    case "done":
      return (
        <>
          <circle cx="8" cy="8" r="7" fill={color} />
          <path
            d="m5 8.2 2 2 4-4.4"
            fill="none"
            className="stroke-surface"
            strokeWidth="1.8"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
        </>
      );
    case "canceled":
      return (
        <>
          <circle cx="8" cy="8" r="6" fill="none" stroke={color} strokeWidth="2" />
          <path d="m4 12 8-8" stroke={color} strokeWidth="2" />
        </>
      );
  }
}

export function StatusIcon({
  category,
  color,
  size = 16,
  decorative,
}: {
  category: StatusCategory;
  color: string;
  size?: 14 | 16;
  /** 外側が名前を持つときに読み上げから外す。 */
  decorative?: boolean;
}) {
  return (
    <svg
      {...(decorative ? { "aria-hidden": true as const } : { role: "img", "aria-label": names[category] })}
      data-category={category}
      width={size}
      height={size}
      viewBox="0 0 16 16"
      className="shrink-0"
    >
      {/* 地との境の薄い輪郭(§5.2) */}
      <circle cx="8" cy="8" r="7.5" fill="none" className="stroke-outline" strokeWidth="1" />
      <Shape category={category} color={color} />
    </svg>
  );
}
