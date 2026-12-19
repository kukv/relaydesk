#!/bin/bash
set -euo pipefail

# Creates additional databases and roles at first-time Postgres init.
# The default DB (POSTGRES_DB=relaydesk) is created by the postgres image itself.

psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" <<-EOSQL
    CREATE USER zitadel WITH PASSWORD 'zitadel';
    CREATE DATABASE zitadel OWNER zitadel;
    -- mcp モードが繋ぐ、所有者でないロール。付与は server の migrate が流す。
    CREATE ROLE relaydesk_mcp LOGIN PASSWORD 'relaydesk_mcp';
EOSQL
