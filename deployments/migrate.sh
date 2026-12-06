#!/usr/bin/env bash
set -euo pipefail
cd -- "$(dirname -- "${BASH_SOURCE[0]}")"
compose=(docker compose -f docker-compose.yml)
target=${1:-all}
mode=${2:-up}

if [[ $# -gt 2 || ! "$target" =~ ^(all|payment|management|moodle)$ || ! "$mode" =~ ^(up|status|reset-orders)$ ]]; then
  echo 'Usage: ./migrate.sh [all|payment|management|moodle] [up|status|reset-orders]' >&2
  exit 2
fi
if [[ "$mode" == reset-orders && "$target" != payment ]]; then
  echo 'reset-orders is only supported for payment' >&2
  exit 2
fi

ensure_postgres() {
  "${compose[@]}" up -d --wait postgres
}

ensure_management() {
  "${compose[@]}" up -d --wait management
}

ensure_moodle() {
  "${compose[@]}" up -d --wait moodle
}

if [[ "$target" == moodle ]]; then
  [[ "$mode" == up ]] || { echo 'Moodle uses its native upgrade.php; only up is supported' >&2; exit 2; }
  ensure_moodle
  exec "${compose[@]}" exec -T --user www-data moodle php /var/www/html/admin/cli/upgrade.php --non-interactive
fi

if [[ "$target" == all || "$target" == payment || "$target" == management ]]; then
  ensure_postgres
fi

if [[ "$target" == all || "$target" == management ]]; then
  [[ "$mode" == up ]] || { echo 'Management migrations run on service startup; only up is supported' >&2; exit 2; }
  ensure_management
fi

if [[ "$target" == all || "$target" == payment ]]; then
  case "$mode" in
    up) command=(migrate) ;;
    status) command=(migrate-status) ;;
    reset-orders)
      [[ "${CONFIRM_RESET_ORDERS:-}" == yes ]] || { echo 'Set CONFIRM_RESET_ORDERS=yes explicitly.' >&2; exit 2; }
      if [[ -n "$(${compose[@]} ps --status running -q payment)" ]]; then
        echo 'Stop payment with docker compose stop payment before resetting its orders.' >&2
        exit 2
      fi
      command=(reset-orders --confirm)
      ;;
  esac
  "${compose[@]}" run --rm --no-deps payment ./service "${command[@]}"
fi
