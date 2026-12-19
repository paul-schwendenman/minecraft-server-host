#!/usr/bin/env bash
set -euo pipefail

# systemd completes the conflicting world's ExecStopPost before reaching here.
# The next regular idle check handles poweroff, including on failure or timeout.
[[ ${MC_MAP_BUILD_MODE:-} == shutdown ]] || exit 0
# Refuse to render if the template was not upgraded with its Conflicts=.
running=$(systemctl list-units --state=running --no-legend --plain 'minecraft@*.service')
if [[ -n "$running" ]]; then
  echo "Refusing idle render while Minecraft is running" >&2
  exit 1
fi
read -r world < /run/autoshutdown/idle-world
[[ $world =~ ^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$ ]] || exit 1
if [[ ! -f /srv/minecraft-server/$world/map-config.yml ]]; then
  echo "No map configuration for $world, skipping render"
  exit 0
fi
minecraftctl map build now "$world"
minecraftctl map manifest "$world" --update-index
if [[ ${MC_UPLOAD_SHUTDOWN_MAPS:-false} == true ]]; then
  : "${MC_MAP_BUCKET:?Upload requires MC_MAP_BUCKET}"
  backup-maps.sh "$world" --keep-existing
fi
