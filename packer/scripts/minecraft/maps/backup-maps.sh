#!/usr/bin/env bash
set -euo pipefail

WORLD="${1:-all}"
sync_flags=(--delete)
# Local idle builds can coexist with maps published by a different machine.
# A partial local tree must never remove those objects.
if [[ ${2:-} == --keep-existing ]]; then sync_flags=(); fi
BASE_DIR="/var/www/map"
BUCKET="${MC_MAP_BUCKET:-}"

if [[ -z "$BUCKET" ]]; then
  echo "No MC_MAP_BUCKET set; skipping map backup"
  exit 0
fi

if ! command -v aws >/dev/null 2>&1; then
  if [[ ${2:-} == --keep-existing ]]; then
    echo "AWS CLI required for shutdown upload" >&2
    exit 1
  fi
  echo "AWS CLI not installed; skipping map backup"
  exit 0
fi

backup_world() {
  local world="$1"
  local dir="${BASE_DIR}/${world}"

  if [[ -d "$dir" ]]; then
    echo "Backing up maps for $world → s3://$BUCKET/maps/$world/"


    ### Replace aws sync
    # rclone sync /srv/minecraft-server/maps/ s3:minecraft-test-maps/maps \
    #   --s3-provider AWS \
    #   --s3-region us-east-2 \
    #   --fast-list \
    #   --checkers 16 \
    #   --transfers 8 \
    #   --progress

    aws s3 sync "$dir" "s3://$BUCKET/maps/$world/" "${sync_flags[@]}" --no-progress
    echo "Backup complete for $world."
  else
    echo "Skipping missing map directory: $dir"
  fi
}

backup_root_files() {
  local f
  for f in "$1/world_manifest.json" "$1/index.html"; do
    if [[ -f "$f" ]]; then
      echo "Backing up $(basename "$f") → s3://$BUCKET/maps/"
      aws s3 cp "$f" "s3://$BUCKET/maps/$(basename "$f")" --no-progress
    fi
  done
}

# In shutdown mode the argument is always one literal world name.
if [[ "$WORLD" == "all" && ${2:-} != --keep-existing ]]; then
  echo "Backing up all maps under $BASE_DIR"
  for d in "${BASE_DIR}"/*; do
    if [[ -d "$d" ]]; then
      backup_world "$(basename "$d")"
    fi
  done
  echo "All map backups complete."
else
  backup_world "$WORLD"
fi

# Rebuild both listings from the published siblings and only the world we
# just uploaded. Keep this staging tree separate from Caddy's local index.
if [[ ${2:-} == --keep-existing ]]; then
  stage=$(mktemp -d)
  trap 'rm -rf "$stage"' EXIT
  key=maps/world_manifest.json
  # Only a successful listing with no exact match means a first publication.
  listed=$(aws s3api list-objects-v2 --bucket "$BUCKET" --prefix "$key" --output json)
  exists=$(jq -er --arg key "$key" '
    select(type == "object" and ((.Contents // []) | type == "array"))
    | any(.Contents[]?; .Key == $key) | tostring
  ' <<< "$listed")
  if [[ $exists == true ]]; then
    aws s3 cp "s3://$BUCKET/$key" "$stage/previous.json" --no-progress
  else
    echo '[]' > "$stage/previous.json"
  fi

  jq -e --arg world "$WORLD" --slurpfile local "$BASE_DIR/$WORLD/manifest.json" '
    def valid: test("^[A-Za-z0-9_][A-Za-z0-9_.-]*\\z");
    select(type == "array" and ($local | length == 1) and $local[0].world == $world)
    | map(select(.world != $world)) + $local
    | select(all(.[]; (.world | valid) and (.maps | type == "array") and all(.maps[]; .name | valid)))
    | sort_by(.world)
  ' "$stage/previous.json" > "$stage/merged.json"

  mkdir "$stage/maps"
  jq -c '.[]' "$stage/merged.json" > "$stage/entries"
  while read -r entry; do
    dir="$stage/maps/$(jq -r .world <<< "$entry")"
    mkdir "$dir"
    printf '%s\n' "$entry" > "$dir/manifest.json"
    while read -r name; do
      [[ -z $name ]] || mkdir -p "$dir/$name"
    done <<< "$(jq -r '.maps[].name' <<< "$entry")"
  done < "$stage/entries"
  minecraftctl map index --maps-dir "$stage/maps"
  # The CLI skips unreadable manifests. Never publish a shortened listing.
  jq -e --slurpfile expected "$stage/merged.json" 'map(.world) == ($expected[0] | map(.world))' "$stage/maps/world_manifest.json" >/dev/null
  test -s "$stage/maps/index.html"
  backup_root_files "$stage/maps"
else
  backup_root_files "$BASE_DIR"
fi
