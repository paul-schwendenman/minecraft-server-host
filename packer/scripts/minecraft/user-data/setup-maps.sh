#!/usr/bin/env bash
set -euo pipefail

# No arguments on legacy stacks. Explicit modes replace every map timer;
# world backup timers and the stop-time backup are independent.
mode=${1:-}
serve=${2:-false}
upload=${3:-false}
if [[ -n $mode ]]; then
  case "$mode:$serve:$upload" in
    shutdown:true:true|shutdown:true:false|shutdown:false:true|shutdown:false:false|offbox:false:false|disabled:false:false) ;;
    *) echo "Invalid map mode or local options" >&2; exit 1 ;;
  esac

  cat > /etc/minecraft-maps.env <<EOF
MC_MAP_BUILD_MODE=$mode
MC_SERVE_LOCAL_MAPS=$serve
MC_UPLOAD_SHUTDOWN_MAPS=$upload
EOF
  chmod 0644 /etc/minecraft-maps.env

  # Include timers that have been enabled but have not started this boot.
  timers=$(systemctl list-unit-files 'minecraft-map-*.timer' --state=enabled --no-legend --no-pager)
  while read -r unit _; do
    [[ -n "$unit" ]] || continue
    systemctl disable --now "$unit"
  done <<< "$timers"
  systemctl stop 'minecraft-map-*.timer'
  if [[ $serve == false ]]; then
    systemctl disable --now caddy
  fi
  [[ $mode == shutdown ]] || exit 0
fi

mkdir -p /srv/minecraft-server/maps
chown minecraft:minecraft /srv/minecraft-server/maps
if [ ! -L /var/www/map ]; then
  rm -rf /var/www/map
  ln -s /srv/minecraft-server/maps /var/www/map
fi

# Start with the baked HTTP config. configure-caddy.sh sets up HTTPS when
# the host also has a domain. Legacy deployments use the old default.
if [[ -z $mode || $serve == true ]]; then
  systemctl enable --now caddy
fi
