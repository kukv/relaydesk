// スヌーズの選択肢(計画の判断: 1 時間後 / 明日の 9:00 / 来週の月曜 9:00、どれもローカル時刻)。
// 日付は new Date(年, 月, 日 + n, 9) で作り、夏時間の日でも 9:00 にそろえる

export type SnoozeChoice = { label: string; until: string };

export function snoozeChoices(now: Date): SnoozeChoice[] {
  const at9 = (days: number) => new Date(now.getFullYear(), now.getMonth(), now.getDate() + days, 9);
  // 次の週(日曜始まり)の月曜。日曜は明日でなく 8 日後(「明日 9:00」と重ならない)、金曜は 3 日後、月曜は 7 日後
  const nextMonday = 8 - now.getDay();
  return [
    { label: "1 時間後", until: new Date(now.getTime() + 60 * 60 * 1000).toISOString() },
    { label: "明日 9:00", until: at9(1).toISOString() },
    { label: "来週の月曜 9:00", until: at9(nextMonday).toISOString() },
  ];
}
