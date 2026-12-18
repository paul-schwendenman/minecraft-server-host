#!/usr/bin/env bash
set -uo pipefail

# ExecStop for minecraft@.service: ask the server to save and stop, then wait
# for java to exit, so systemd's SIGTERM is only the last resort.
#
# Usage: /usr/local/libexec/minecraft/stop WORLD MAINPID
#
# systemd runs ExecStop even when java has already exited on its own (a crash,
# or `stop` typed at the console), with MAINPID unset. Then there's nothing to
# stop, and it must not write to the FIFO: systemd keeps it open across an
# automatic restart, so the restarted server would read `stop` and shut down.
#
# The request goes through the world's stdin FIFO (minecraft@.socket), which
# needs no RCON password. If the FIFO is missing or can't be written, it goes
# over RCON as before. If neither works, it exits 0 straight away: systemd
# then sends SIGTERM, and the JVM's shutdown hook still saves the world (exit
# 143, covered by SuccessExitStatus=).
#
# The wait is bounded by TimeoutStopSec=: after it, systemd kills this script
# and SIGTERMs java.
#
# Messages go to stderr, which systemd logs under the unit.

WORLD="${1:-}"
MAINPID="${2:-}"
[[ -n "${WORLD}" ]] || { echo "Usage: /usr/local/libexec/minecraft/stop WORLD MAINPID" >&2; exit 2; }

if ! [[ "${MAINPID}" =~ ^[0-9]+$ ]] || ! kill -0 "${MAINPID}" 2>/dev/null; then
  echo "minecraft-stop: ${WORLD} isn't running (MAINPID '${MAINPID}'), nothing to stop" >&2
  exit 0
fi

FIFO="/run/minecraft/${WORLD}.stdin"
COMMANDS=("say SERVER SHUTTING DOWN. Saving map..." "save-all" "stop")

log() {
  echo "minecraft-stop: $1" >&2
}

# One write of under 4 KB, so the three lines arrive together. timeout: if
# java has stopped reading, the pipe fills and the write would block.
send_fifo() {
  [[ -p "${FIFO}" ]] || return 1
  # shellcheck disable=SC2016 # expanded by the inner bash
  timeout 10 bash -c 'printf "%s\n" "${@:2}" > "$1"' _ "${FIFO}" "${COMMANDS[@]}"
}

send_rcon() {
  local cmd
  for cmd in "${COMMANDS[@]}"; do
    timeout 30 minecraftctl rcon send "${cmd}" || return 1
  done
}

if send_fifo; then
  log "asked ${WORLD} to stop through ${FIFO}"
elif send_rcon; then
  log "asked ${WORLD} to stop over RCON (${FIFO} unavailable)"
else
  log "couldn't ask ${WORLD} to stop (no FIFO or RCON); leaving it to SIGTERM"
  exit 0
fi

while kill -0 "${MAINPID}" 2>/dev/null; do
  sleep 1
done
log "${WORLD} exited"
exit 0
