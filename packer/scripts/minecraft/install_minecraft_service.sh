#!/usr/bin/env bash
set -euxo pipefail

SRC_DIR="/tmp/scripts/minecraft"

# --- Install systemd units ---
sudo install -Dm644 "${SRC_DIR}/minecraft@.service" /etc/systemd/system/minecraft@.service
# stdin FIFO for the service; started by it, so it's never enabled
sudo install -Dm644 "${SRC_DIR}/minecraft@.socket" /etc/systemd/system/minecraft@.socket

# Gate for the ExecStopPost drop-ins (world backup, map build) installed later.
# Kept off the PATH: only those drop-ins run it.
sudo install -Dm755 "${SRC_DIR}/minecraft-stop-gate.sh" /usr/local/libexec/minecraft/stop-gate
# ExecStop: save and stop through the stdin FIFO, then wait for java to exit
sudo install -Dm755 "${SRC_DIR}/minecraft-stop.sh" /usr/local/libexec/minecraft/stop

sudo systemctl daemon-reexec
sudo systemctl daemon-reload
