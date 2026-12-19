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
  for f in "${BASE_DIR}/world_manifest.json" "${BASE_DIR}/index.html"; do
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

# Always sync root-level manifest files (small files, updated after each rebuild)
backup_root_files
