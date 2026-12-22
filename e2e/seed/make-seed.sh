#!/usr/bin/env bash
# テストデータ(seed.sql)を一度だけ作る: 空の DB の上で make-seed.spec.ts を画面で流し、pg_dump する。
# seed.sql は一度作ったら作り直さない(古い版のデータの上で新しい版が動くことを確かめるため)。
# 新しい種類のデータが要るときは、別のファイルとして 03-<内容>.sql 以降の番号で足す
# (initdb は名前の順に流すので、02-seed-<内容>.sql のような名前は 02-seed.sql より先に流れ得る)。
# 03 以降はこの手順(pg_dump は DB の全体を出す)では作れないので、seed.sql の上に足す INSERT などを手で書き、
# e2e/compose.yml の postgres の volumes にマウントの行を足す。
# 作り直すとき(テストデータを壊してしまったなど)だけ、E2E_SEED_OVERWRITE=1 を付けて流す。
set -euo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
compose=(docker compose -f "$root/e2e/compose.yml" -p relaydesk-e2e)
out="$root/e2e/seed/seed.sql"

if [[ -f "$out" && "${E2E_SEED_OVERWRITE:-}" != "1" ]]; then
  echo "$out はもうある。作り直さない(どうしても作り直すなら E2E_SEED_OVERWRITE=1)" >&2
  exit 1
fi
# ヘッダに書くコミットが、データを作った手順(make-seed.spec.ts など)の実態と合うよう、未コミットの変更があれば止める。
# 上書きの許可とは別の話なので、E2E_SEED_OVERWRITE=1 でも通さない(先にコミットしてから作る)。
if [[ -n "$(git -C "$root" status --porcelain)" ]]; then
  echo "作業ツリーに未コミットの変更がある。コミットしてから作る(ヘッダのコミットが実態と違ってしまうため)" >&2
  exit 1
fi

# 空の DB で立てるので、片付けでも同じ値を渡す(compose.yml が E2E_SEED を読む)
export E2E_SEED=/dev/null
trap '"${compose[@]}" down -v' EXIT

E2E_KEEP=1 E2E_MAKE_SEED=1 "$root/e2e/run.sh" --project=make-seed

{
  echo "-- relaydesk の E2E のテストデータ(e2e/seed/make-seed.sh で作った pg_dump の出力)"
  echo "-- 作った日: $(date +%Y-%m-%d)  元のコミット: $(git -C "$root" rev-parse --short HEAD)"
  echo "-- 作り直さないこと。新しい種類のデータは別のファイルとして、03-<内容>.sql 以降の番号で足す"
  echo
  "${compose[@]}" exec -T postgres pg_dump -U relaydesk --no-owner --no-privileges relaydesk
} >"$out.tmp"
mv "$out.tmp" "$out"
echo "書き出した: $out"
