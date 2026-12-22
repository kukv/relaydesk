#!/usr/bin/env bash
# E2E を流す: SPA のビルド → Go のビルド → E2E 専用の依存の起動 → Playwright → 後片付け。手元も CI もこれを流す。
# 引数はそのまま playwright test に渡す(例: e2e/run.sh --grep ログイン)。
#   E2E_SEED: Postgres の initdb で入れるテストデータ(既定 ./seed/seed.sql。e2e/ からの相対)
#   E2E_KEEP=1: 終わっても依存を落とさない(調べるとき用。次に流す前に down -v で消す)
# 前提: web と e2e で npm ci 済み、e2e で npx playwright install chromium 済み。
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
compose=(docker compose -f "$root/e2e/compose.yml" -p relaydesk-e2e)

# テストデータがまだ無いうちは、空のファイルを入れる。
if [[ -z "${E2E_SEED:-}" && ! -f "$root/e2e/seed/seed.sql" ]]; then
  export E2E_SEED=/dev/null
fi

(cd "$root/web" && npm run build)
(cd "$root/server" && go build -o ../e2e/.bin/relaydesk ./cmd/relaydesk)

cleanup() {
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
