// 使用量の月は、サーバが返す UTC の暦月("2026-12" の形)のまま扱う。利用者の時計とタイムゾーンは使わない

/** 月 month の by か月後(負なら前)の月。 */
export function shiftMonth(month: string, by: number): string {
  const [y, m] = month.split("-").map(Number);
  return new Date(Date.UTC(y, m - 1 + by, 1)).toISOString().slice(0, 7);
}

export function monthLabel(month: string): string {
  const [y, m] = month.split("-").map(Number);
  return `${y}年${m}月`;
}
