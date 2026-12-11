import { addDays, isOverdue, parseDay } from "../tasks/dates";

// マイタスクの期限のまとまり(デザイン §8.3)。日付は `YYYY-MM-DD` の文字列のまま比べる

export type DueBucket = "overdue" | "today" | "this-week" | "later" | "none";

/** まとまりの並びと見出し。 */
export const dueBuckets: { key: DueBucket; label: string }[] = [
  { key: "overdue", label: "期限切れ" },
  { key: "today", label: "今日" },
  { key: "this-week", label: "今週" },
  { key: "later", label: "それ以降" },
  { key: "none", label: "期限なし" },
];

/** 期限のまとまり。今週は今日の翌日からその週の日曜まで(日曜の今日なら今週は無い)。 */
export function dueBucket(due: string | null, today: string): DueBucket {
  if (due === null) return "none";
  if (isOverdue(due, today)) return "overdue";
  if (due === today) return "today";
  const sunday = addDays(today, (7 - parseDay(today).getDay()) % 7);
  return due <= sunday ? "this-week" : "later";
}
