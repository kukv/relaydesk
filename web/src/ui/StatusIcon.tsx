import type { components } from "../api/schema.gen";

type StatusCategory = components["schemas"]["StatusCategory"];

const names: Record<StatusCategory, string> = {
  not_started: "未着手",
  in_progress: "進行中",
  in_review: "レビュー",
  done: "完了",
  canceled: "キャンセル",
};

// 分類ごとの形(§5.2)。色はワークスペースのステータスの色で、形で分類を見分けられる
function Shape({ category, color }: { category: StatusCategory; color: string }) {
  switch (category) {
    case "not_started":
      return <circle cx="8" cy="8" r="6" fill="none" stroke={color} strokeWidth="2" strokeDasharray="2.5 2" />;
    case "in_progress":
      return (
        <>
          <circle cx="8" cy="8" r="6" fill="none" stroke={color} strokeWidth="2" />
          <path d="M8 2a6 6 0 0 1 0 12z" fill={color} />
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
}: {
  category: StatusCategory;
  color: string;
  size?: 14 | 16;
}) {
  return (
    <svg
      role="img"
      aria-label={names[category]}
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
