#!/usr/bin/env bash
set -euxo pipefail

SRC_DIR="/tmp/scripts/minecraft/autoshutdown"
DEST_BIN="/usr/local/bin"
DEST_ETC="/etc/systemd/system"
DEST_SUDOERS="/etc/sudoers.d"

sudo install -Dm755 "${SRC_DIR}/autoshutdown.sh" "${DEST_BIN}/autoshutdown.sh"
sudo install -Dm644 "${SRC_DIR}/autoshutdown.service" "${DEST_ETC}/autoshutdown.service"
sudo install -Dm644 "${SRC_DIR}/autoshutdown.timer" "${DEST_ETC}/autoshutdown.timer"
sudo install -Dm440 "${SRC_DIR}/minecraft-shutdown.sudoers" "${DEST_SUDOERS}/minecraft-shutdown"
sudo install -Dm644 "${SRC_DIR}/minecraft-switch-lock.conf" /etc/tmpfiles.d/minecraft-switch-lock.conf
sudo install -Dm644 "${SRC_DIR}/minecraft-console-lock.conf" /etc/tmpfiles.d/minecraft-console-lock.conf

sudo install -Dm755 "${SRC_DIR}/minecraft-idle.sh" /usr/local/libexec/minecraft/idle
sudo install -Dm644 "${SRC_DIR}/minecraft-idle.service" "${DEST_ETC}/minecraft-idle.service"

sudo systemctl daemon-reload
sudo systemctl enable autoshutdown.timer
