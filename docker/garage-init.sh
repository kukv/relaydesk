#!/bin/sh
# ローカルの Garage を宣言的に用意する(compose の garage-init が実行する。何度流してもよい)。
# - layout(1 ノード・容量の割り当て)を確定する
# - バケット relaydesk-attachments を作る
# - 開発用の固定アクセスキーを取り込み、バケットに read / write / owner を付ける
# 固定キーは postgres の relaydesk/relaydesk や garage.toml の admin_token と同じ開発用の値。
# server/internal/config/config.go の STORAGE_* の既定値と一致させ、本番は環境変数で上書きする。
#
# dxflrs/garage は shell を持たない scratch イメージなので、alpine から admin API(:3903)を curl で叩く
# (zitadel-init と同じ方式)。
set -eu

ADMIN="http://garage:3903"
TOKEN="localadmintoken"
BUCKET="relaydesk-attachments"
KEY_NAME="relaydesk-key"
# Garage の形式: アクセスキーは "GK" + 24 桁の 16 進、シークレットは 64 桁の 16 進。
ACCESS_KEY="GKdeadbeefdeadbeefdeadbeef"
SECRET_KEY="deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef"

echo "[garage-init] installing curl/jq ..."
apk add --no-cache curl jq >/dev/null

# $1=METHOD $2=PATH(クエリを含む) $3=BODY(任意)
api() {
  if [ "$#" -ge 3 ]; then
    curl -fsS -X "$1" "$ADMIN$2" -H "Authorization: Bearer $TOKEN" \
      -H "Content-Type: application/json" -d "$3"
  else
    curl -fsS -X "$1" "$ADMIN$2" -H "Authorization: Bearer $TOKEN"
  fi
}

echo "[garage-init] waiting for garage admin API ..."
i=0
until api GET /v2/GetClusterStatus >/dev/null 2>&1; do
  i=$((i + 1)); [ "$i" -gt 60 ] && { echo "[garage-init] garage not ready, abort"; exit 1; }
  sleep 2
done

# --- layout ---
# ノードにロールが割り当て済みなら何もしない。未割り当てならロールを足して次の版を適用する(容量はバイトで 1GB)。
NODE_ID="$(api GET /v2/GetClusterStatus | jq -r '.nodes[0].id')"
ROLE="$(api GET /v2/GetClusterLayout | jq -r --arg id "$NODE_ID" '.roles[] | select(.id==$id) | .id')"
if [ -z "$ROLE" ]; then
  NEXT_VER="$(( $(api GET /v2/GetClusterLayout | jq -r '.version') + 1 ))"
  api POST /v2/UpdateClusterLayout \
    "{\"roles\":[{\"id\":\"$NODE_ID\",\"zone\":\"dc1\",\"capacity\":1000000000,\"tags\":[]}]}" >/dev/null
  api POST /v2/ApplyClusterLayout "{\"version\":$NEXT_VER}" >/dev/null
  echo "[garage-init] assigned layout (v$NEXT_VER) to $NODE_ID"
else
  echo "[garage-init] reuse layout for $NODE_ID"
fi

# --- バケット ---
BUCKET_ID="$(api GET "/v2/GetBucketInfo?globalAlias=$BUCKET" 2>/dev/null | jq -r '.id // empty' || true)"
if [ -z "$BUCKET_ID" ]; then
  BUCKET_ID="$(api POST /v2/CreateBucket "{\"globalAlias\":\"$BUCKET\"}" | jq -r '.id')"
  echo "[garage-init] created bucket $BUCKET = $BUCKET_ID"
else
  echo "[garage-init] reuse bucket $BUCKET = $BUCKET_ID"
fi

# --- アクセスキー(固定の開発用キーを取り込む) ---
if api GET "/v2/GetKeyInfo?id=$ACCESS_KEY" >/dev/null 2>&1; then
  echo "[garage-init] reuse key $ACCESS_KEY"
else
  api POST /v2/ImportKey \
    "{\"accessKeyId\":\"$ACCESS_KEY\",\"secretAccessKey\":\"$SECRET_KEY\",\"name\":\"$KEY_NAME\"}" >/dev/null
  echo "[garage-init] imported key $ACCESS_KEY"
fi

# --- バケットへの権限(何度付けても同じ状態になる) ---
api POST /v2/AllowBucketKey \
  "{\"bucketId\":\"$BUCKET_ID\",\"accessKeyId\":\"$ACCESS_KEY\",\"permissions\":{\"read\":true,\"write\":true,\"owner\":true}}" >/dev/null

echo "[garage-init] bucket=$BUCKET key=$ACCESS_KEY ready"
