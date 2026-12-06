#!/usr/bin/env bash
set -euo pipefail

cd -- "$(dirname -- "${BASH_SOURCE[0]}")"

if [[ ! -e .env ]]; then
  umask 077
  config=$(mktemp .env.XXXXXX)
  trap 'rm -f -- "$config"' EXIT
  while IFS= read -r line; do
    case "$line" in
      POSTGRES_PASSWORD=|MOODLE_DB_PASS=|PAYMENT_DB_PASS=|MANAGEMENT_DB_PASS=|MANAGEMENT_INTERNAL_TOKEN=|PAYMENT_INTERNAL_TOKEN=|PROVISION_MEDIA_TOKEN=)
        secret=$(openssl rand -hex 32)
        printf '%s%s\n' "$line" "$secret" ;;
      MOODLE_CREDENTIALS_KEY=)
        secret=$(openssl rand -base64 32)
        printf '%s%s\n' "$line" "$secret" ;;
      *)
        printf '%s\n' "$line" ;;
    esac
  done < .env.example > "$config"
  ln -- "$config" .env
  rm -- "$config"
  trap - EXIT
fi

docker compose --env-file .env up --build -d --wait
