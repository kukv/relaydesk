#!/usr/bin/env bash
# テストデータ(seed.sql)を一度だけ作る: 空の DB の上で make-seed.spec.ts を画面で流し、pg_dump する。
# seed.sql は一度作ったら作り直さない(古い版のデータの上で新しい版が動くことを確かめるため)。
# 新しい種類のデータが要るときは、別のファイル(02-seed-<内容>.sql など)として足す。
set -euo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
compose=(docker compose -f "$root/e2e/compose.yml" -p relaydesk-e2e)
out="$root/e2e/seed/seed.sql"

# 空の DB で立てるので、片付けでも同じ値を渡す(compose.yml が E2E_SEED を読む)
export E2E_SEED=/dev/null
trap '"${compose[@]}" down -v' EXIT

E2E_KEEP=1 E2E_MAKE_SEED=1 "$root/e2e/run.sh" --project=make-seed

{
  echo "-- relaydesk の E2E のテストデータ(e2e/seed/make-seed.sh で作った pg_dump の出力)"
  echo "-- 作った日: $(date +%Y-%m-%d)  元のコミット: $(git -C "$root" rev-parse --short HEAD)"
  echo "-- 作り直さないこと。新しい種類のデータは別のファイル(02-seed-<内容>.sql など)で足す"
  echo
  "${compose[@]}" exec -T postgres pg_dump -U relaydesk --no-owner --no-privileges relaydesk
} >"$out.tmp"
mv "$out.tmp" "$out"
echo "書き出した: $out"
