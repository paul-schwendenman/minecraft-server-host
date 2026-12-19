#!/usr/bin/env bash
set -Eeuo pipefail

# Idle-check state lives on tmpfs (/run), created for the service user by
# RuntimeDirectory= in autoshutdown.service. It must NOT live on the EBS volume:
# that volume's root directory keeps the numeric owner from whichever AMI created
# it, so the minecraft user can silently lose write access after an AMI rebuild.
# tmpfs also means a stale marker never survives a reboot.
STATE_DIR="/run/autoshutdown"
TOUCH_FILE="${STATE_DIR}/no_one_playing"

# Unexpected failures under `set -e` used to be visible only as a failed unit.
trap 'logger -p user.err -t autoshutdown "Unexpected failure at line ${LINENO} (exit status $?)"' ERR

# Held (shared) by every `minecraftctl console` open on the instance.
# minecraft-console-lock.conf (tmpfiles.d) creates it at boot; a missing file
# means no console.
CONSOLE_LOCK="/run/minecraft-console.lock"

# True when a console holds its lock. When none does, this script now holds it
# (exclusive, fd 8) until it's released or the script exits, so a console
# starting meanwhile waits for it.
console_open() {
  [[ -e "${CONSOLE_LOCK}" ]] || return 1
  exec 8<"${CONSOLE_LOCK}"
  if flock -n 8; then
    return 1
  fi
  exec 8<&-
  return 0
}

power_off() {
  # Check for a console again: one may have opened since the check below,
  # e.g. during the RCON call (up to 30s), and once the box is off there's no
  # next check. The lock stays held, so none can open from here to poweroff.
  if console_open; then
    rm -f "${TOUCH_FILE}"
    logger -t autoshutdown "Skipping shutdown: server console opened"
    exit 0
  fi
  if [[ -n "$running" && ( ${MC_MAP_BUILD_MODE:-} == shutdown || ${IDLE_ACTION:-poweroff} == stop ) ]]; then
    # Never stop multiple worlds based on the player count of a single server.
    if [[ $running == *$'\n'* || ! $running =~ ^minecraft@([a-zA-Z0-9_][a-zA-Z0-9_.-]*)\.service[[:space:]] ]]; then
      logger -p user.err -t autoshutdown "Cannot identify a single running world"
      exit 1
    fi
    printf '%s\n' "${BASH_REMATCH[1]}" > "${STATE_DIR}/idle-world"
    rm -f "${TOUCH_FILE}"
    logger -t autoshutdown "$1, stopping Minecraft for idle shutdown"
    sudo /usr/bin/systemctl --no-block start minecraft-idle.service
    exit 0
  fi
  [[ ${IDLE_ACTION:-poweroff} == poweroff ]] || exit 0
  logger -t autoshutdown "$1, shutting down now"
  rm -f "${TOUCH_FILE}"
  sudo /sbin/poweroff
  exit 0
}

# Skip shutdown while someone has an interactive SSH session. sshd titles each
# session's process "<user>@pts/N" (or "<user>@notty" for `ssh host cmd`), as
# "sshd-session: ..." on OpenSSH >= 9.8 and "sshd: ..." before. `who` can't be
# used: Ubuntu 26.04 has no /run/utmp, so it never lists anyone.
SSH_SESSIONS=$(pgrep -af '^sshd(-session)?: [^ ]+@pts/' || true)
if [[ -n "${SSH_SESSIONS}" ]]; then
  rm -f "${TOUCH_FILE}"
  logger -t autoshutdown "Skipping shutdown: active SSH session(s): $(echo "${SSH_SESSIONS}" | sed 's/^[0-9]* sshd[^:]*: //' | paste -sd ' ' -)"
  exit 0
fi

# Skip while `minecraftctl world switch` runs (it holds this lock): mid-switch
# no world may be running, which would otherwise power off straight away. Keep
# holding it until this script exits, so a switch can't start between the check
# and the shutdown decision below (a switch waits a few seconds for it).
# minecraft-switch-lock.conf (tmpfiles.d) creates the file at boot; this user
# can't create files in /run, so without it there's nothing to check.
SWITCH_LOCK="/run/minecraft-switch.lock"
if [[ -e "${SWITCH_LOCK}" ]]; then
  exec 9<"${SWITCH_LOCK}"
  if ! flock -n 9; then
    rm -f "${TOUCH_FILE}"
    logger -t autoshutdown "Skipping shutdown: world switch in progress"
    exit 0
  fi
else
  logger -p user.warning -t autoshutdown "${SWITCH_LOCK} missing, can't tell whether a world switch is running"
fi

# Skip while a `minecraftctl console` is open on the instance: each one holds a
# shared lock, so this exclusive try fails while any is. SSM sessions don't
# show up in the SSH check above, and a console is someone at the server.
# Unlike the switch lock it's released straight away, so a console opening
# during the RCON call below doesn't wait for it; power_off checks again.
if console_open; then
  rm -f "${TOUCH_FILE}"
  logger -t autoshutdown "Skipping shutdown: server console open"
  exit 0
fi
exec 8<&-

# Skip while maps are being built or uploaded: a render can take a long time,
# and powering off mid-build loses it (and the S3 upload that follows). Checked
# before the running-world test, since a build can run with no world up.
# Matches the process however it was started (timer, `map build start`, by
# hand), along with the manifest step and the upload after it. uNmINeD runs as
# a child of `minecraftctl map build`, so it's covered too.
#
# The idle marker is kept: a build isn't activity, so a box that was already
# idle powers off at the first check after the build ends instead of starting
# the count over. That check still asks RCON, so players who joined meanwhile
# clear it as usual.
if [[ ${MC_MAP_BUILD_MODE:-shutdown} == shutdown ]]; then
  MAP_WORK=$(pgrep -af '(^|/)minecraftctl map (build now|manifest)( |$)|(^|/)backup-maps\.sh( |$)' || true)
  if [[ -n "${MAP_WORK}" ]]; then
    logger -t autoshutdown "Skipping shutdown: map build/upload running: $(echo "${MAP_WORK}" | sed 's/^[0-9]* //' | paste -sd ';' -)"
    exit 0
  fi
fi

# A oneshot is activating until its last command exits. Also check queued
# jobs while systemd is still stopping Java or waiting on the backup.
if [[ ${MC_MAP_BUILD_MODE:-} == shutdown || ${IDLE_ACTION:-poweroff} == stop ]]; then
  jobs=$(systemctl list-jobs --no-legend --no-pager)
  if [[ "$jobs" == *minecraft-idle.service* || "$jobs" == *minecraft@*.service* ]]; then
    logger -t autoshutdown "Skipping shutdown: world transition or idle job in progress"
    exit 0
  fi
fi

# Skip while world backups run, for the same reasons and keeping the idle marker
# the same way. Powering off mid-backup leaves a stale restic lock and loses the
# snapshot; mid-prune or mid-restore it can leave the repo or a world half
# rewritten. Covers the timers, the stop-time backup (ExecStopPost runs after
# the world leaves "running", so the check above would otherwise power off) and
# runs by hand. restic itself is matched too, as the commands' child and for
# restic run directly; anchored so a path to it in another command doesn't count.
BACKUP_WORK=$(pgrep -af '(^|/)minecraftctl backup (create|prune|restore|rotate-password)( |$)|^([^ ]*/)?restic( |$)' || true)
if [[ -n "${BACKUP_WORK}" ]]; then
  logger -t autoshutdown "Skipping shutdown: world backup running: $(echo "${BACKUP_WORK}" | sed 's/^[0-9]* //' | paste -sd ';' -)"
  exit 0
fi

# Check if any minecraft service is running
running=$(systemctl list-units --type=service --state=running 'minecraft@*.service' --no-legend --plain 2>/dev/null)

if [[ -z "$running" ]]; then
  power_off "No minecraft services running"
fi

# Load shared RCON settings for minecraftctl
# minecraftctl reads RCON_PASSWORD, RCON_HOST, and RCON_PORT from environment variables
if [[ -r /etc/minecraft.env ]]; then
  source /etc/minecraft.env
elif [[ -z ${RCON_PASSWORD:-} ]]; then
  echo "Error: /etc/minecraft.env not readable" >&2
  exit 1
fi

command -v minecraftctl >/dev/null 2>&1 || {
  echo "Error: minecraftctl not found" >&2
  exit 1
}

# Capture stderr too: minecraftctl logs why RCON failed there. Bound the call so
# a wedged server can't hang the check (the unit also has TimeoutStartSec=).
# Any failure counts as 0 players, so a broken RCON still lets the box shut down.
RCON_STATUS=0
OUTPUT=$(timeout 30 minecraftctl rcon send "list" 2>&1) || RCON_STATUS=$?
COUNT=$(echo "$OUTPUT" | sed -n 's/.*There are \([0-9]*\).*/\1/p' | head -1)
if [[ -z "${COUNT}" ]]; then
  if [[ "${RCON_STATUS}" -eq 124 ]]; then
    logger -p user.warning -t autoshutdown "RCON timed out after 30s, treating as 0 players"
  elif [[ "${OUTPUT}" == *"authentication failed"* ]]; then
    logger -p user.warning -t autoshutdown "RCON auth failed (password mismatch; try 'minecraftctl config sync <world>'), treating as 0 players"
  else
    logger -t autoshutdown "Failed to parse player count from RCON output (exit ${RCON_STATUS}): ${OUTPUT}"
  fi
  COUNT=0
fi
logger -t autoshutdown "RCON reports $COUNT players online"

if [[ "${COUNT}" -eq 0 ]]; then
  if [[ -f "${TOUCH_FILE}" ]]; then
    power_off "No players - second check"
  fi

  if mkdir -p "${STATE_DIR}" && touch "${TOUCH_FILE}"; then
    logger -t autoshutdown "No players — first check, will shut down next time"
  else
    # Without the marker there is no way to count consecutive idle checks. Fail
    # toward shutdown (one idle check instead of two) rather than running forever.
    logger -p user.err -t autoshutdown "Cannot write ${TOUCH_FILE}; treating this idle check as the second"
    power_off "No players - state file unwritable"
  fi
else
  rm -f "${TOUCH_FILE}"
  logger -t autoshutdown "Players online — skipping shutdown"
fi
