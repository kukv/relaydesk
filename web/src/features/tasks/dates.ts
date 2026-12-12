// 日付(期限・開始日)は API と同じ `YYYY-MM-DD` の文字列のまま扱う。
// Date に変えるときはローカルの正午で作り、UTC との差で日付が前後にずれないようにする。

const DAY_MS = 24 * 60 * 60 * 1000;

function pad(n: number): string {
  return String(n).padStart(2, "0");
}

function parts(s: string): [number, number, number] {
  const [y, m, d] = s.split("-").map(Number);
  return [y, m, d];
}

// 時刻を持たない日の通し番号(UTC の 0 時で数えるので夏時間の影響を受けない)
function dayNumber(s: string): number {
  const [y, m, d] = parts(s);
  return Date.UTC(y, m - 1, d) / DAY_MS;
}

/** ローカルの今日を `YYYY-MM-DD` で返す。 */
export function todayString(now: Date = new Date()): string {
  return `${now.getFullYear()}-${pad(now.getMonth() + 1)}-${pad(now.getDate())}`;
}

/** `YYYY-MM-DD` をその日のローカルの正午の Date にする。 */
export function parseDay(s: string): Date {
  const [y, m, d] = parts(s);
  return new Date(y, m - 1, d, 12);
}

/** n 日後(負なら前)の日。 */
export function addDays(s: string, n: number): string {
  const date = new Date((dayNumber(s) + n) * DAY_MS);
  return `${date.getUTCFullYear()}-${pad(date.getUTCMonth() + 1)}-${pad(date.getUTCDate())}`;
}

/** a から b まで何日か(b が後なら正)。 */
export function diffDays(a: string, b: string): number {
  return dayNumber(b) - dayNumber(a);
}

/** 期限が今日より前か。日付の文字列のまま比べる。 */
export function isOverdue(due: string | null | undefined, today: string): boolean {
  return due != null && due < today;
}

/** 一覧に出す短い日付。今日と同じ年なら `M/D`、違えば `YYYY/M/D`。文字列から作るのでタイムゾーンでずれない。 */
export function shortDay(s: string, today: string): string {
  const [y, m, d] = parts(s);
  return y === parts(today)[0] ? `${m}/${d}` : `${y}/${m}/${d}`;
}

/** 日時(ISO 8601)をローカル時刻の `YYYY/MM/DD HH:mm` にする(詳細の作成日時・最終更新日)。 */
export function dateTimeText(iso: string): string {
  const d = new Date(iso);
  return `${d.getFullYear()}/${pad(d.getMonth() + 1)}/${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}
