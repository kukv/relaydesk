#!/usr/bin/env bash
# E2E を流す: SPA のビルド → Go のビルド → E2E 専用の依存の起動 → Playwright → 後片付け。手元も CI もこれを流す。
# 引数はそのまま playwright test に渡す(例: e2e/run.sh --grep ログイン)。
#   E2E_SEED: Postgres の initdb で入れるテストデータ(既定 e2e/seed/seed.sql。相対パスは呼んだ場所からの相対)
#   E2E_KEEP=1: 終わっても依存を落とさない(調べるとき用。次に流す前に down -v で消す)
# 前提: web と e2e で npm ci 済み、e2e で npx playwright install chromium 済み。
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
compose=(docker compose -f "$root/e2e/compose.yml" -p relaydesk-e2e)

# compose は相対パスを e2e/compose.yml の場所から解くので、呼んだ場所からの絶対パスに直して渡す。
# 指定が無ければ e2e/seed/seed.sql、それもまだ無いうちは空のファイル(/dev/null)を入れる。
if [[ -n "${E2E_SEED:-}" ]]; then
  [[ "$E2E_SEED" == /* ]] || E2E_SEED="$PWD/$E2E_SEED"
elif [[ -f "$root/e2e/seed/seed.sql" ]]; then
  E2E_SEED="$root/e2e/seed/seed.sql"
else
  E2E_SEED=/dev/null
fi
export E2E_SEED

(cd "$root/web" && npm run build)
(cd "$root/server" && go build -o ../e2e/.bin/relaydesk ./cmd/relaydesk)

cleanup() {
  local status=$?
  # 失敗したときは、落とす前に依存(Postgres・IdP など)のログを test-results に残す(CI では artifact に上がる)。
  if [[ $status -ne 0 ]]; then
    mkdir -p "$root/e2e/test-results"
    "${compose[@]}" logs --no-color >"$root/e2e/test-results/compose.log" 2>&1 || true
  fi
  if [[ "${E2E_KEEP:-}" == "1" ]]; then
    echo "E2E_KEEP=1: 依存を残す(片付け: ${compose[*]} down -v)"
    return
  fi
  "${compose[@]}" down -v
}
trap cleanup EXIT

"${compose[@]}" up -d --wait postgres nats garage idp
"${compose[@]}" run --rm garage-init

cd "$root/e2e"
npx playwright test "$@"
