#!/usr/bin/env bash
set -euo pipefail
umask 077

service="${1:-}"
case "$service" in
  fe | be | ai) ;;
  *) echo 'Invalid service.' >&2; exit 1 ;;
esac

IFS= read -r -t 15 digest
IFS= read -r -t 15 actor
IFS= read -r -t 15 token
if [[ ! $digest =~ ^sha256:[0-9a-f]{64}$ || ! $actor =~ ^[a-zA-Z0-9][a-zA-Z0-9-]{0,38}(\[bot\])?$ || -z $token ]]; then
  echo 'Invalid registry credentials or image digest.' >&2
  exit 1
fi

cd /srv/dewaloker
exec 9>.release.lock
flock -w 180 9

image_variable="DEWALOKER_${service^^}_IMAGE"
image="ghcr.io/if-2025/dewaloker-$service@$digest"
docker_config=$(mktemp -d)
next_state=
applying_release=false
compose=(docker compose --env-file production.env --env-file images.env)

cleanup() {
  local status=$?
  trap - EXIT
  if [[ $status != 0 && $applying_release == true ]]; then
    echo "Deploy failed for $service. Restoring the previous release." >&2
    "${compose[@]}" logs --tail 30 "$service" >&2 || true
    unset "$image_variable"
    if grep -q "^$image_variable=" images.env; then
      "${compose[@]}" up -d --no-deps --pull never --wait --wait-timeout 90 "$service" || \
        echo "Rollback failed for $service." >&2
    else
      "${compose[@]}" stop "$service" || echo "Could not stop $service." >&2
    fi
  fi
  if [[ -n $next_state ]]; then
    rm -f -- "$next_state"
  fi
  rm -rf -- "$docker_config"
  exit "$status"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

printf '%s' "$token" | docker --config "$docker_config" login ghcr.io --username "$actor" --password-stdin
unset token
docker --config "$docker_config" pull "$image"

next_state=$(mktemp ./images.env.XXXXXX)
awk -F= -v name="$image_variable" -v value="$image" \
  '$1 != name { print } END { print name "=" value }' images.env > "$next_state"
export "$image_variable=$image"
applying_release=true
"${compose[@]}" up -d --no-deps --pull never --wait --wait-timeout 90 "$service"
mv -f -- "$next_state" images.env
applying_release=false
printf 'Deployed %s at %s\n' "$service" "$digest"
