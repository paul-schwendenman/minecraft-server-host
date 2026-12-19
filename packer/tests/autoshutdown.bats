#!/usr/bin/env bats
# Tests for autoshutdown.sh

load test_helper

setup() {
    setup_test_fixtures

    # Create mock commands
    create_mock "logger" 0 ""
    create_mock "sudo" 0 ""
    # macOS has no timeout(1): log the call, then run the wrapped command
    cat > "${MOCK_BIN}/timeout" << 'EOF'
#!/usr/bin/env bash
echo "$0 $@" >> "${TEST_TEMP_DIR}/mock_calls.log"
shift
exec "$@"
EOF
    chmod +x "${MOCK_BIN}/timeout"

    # pgrep matches the regex against a fake process list (mock_processes),
    # printing hits with a pid like `pgrep -af`, exit 1 when nothing matches
    cat > "${MOCK_BIN}/pgrep" << 'EOF'
#!/usr/bin/env bash
echo "$0 $@" >> "${TEST_TEMP_DIR}/mock_calls.log"
grep -nE -- "${!#}" "${TEST_TEMP_DIR}/processes" | sed 's/^\([0-9]*\):/100\1 /'
EOF
    chmod +x "${MOCK_BIN}/pgrep"

    # Processes seen by the SSH check: sshd's listener and a scripted (notty)
    # session, but no interactive one
    mock_processes \
        "sshd: /usr/sbin/sshd -D [listener] 0 of 10-100 startups" \
        "sshd-session: ubuntu [priv]" \
        "sshd-session: ubuntu@notty" \
        "bash -c minecraftctl world list"

    # Create wrapped script
    SCRIPT=$(wrap_script "${SCRIPTS_DIR}/minecraft/autoshutdown/autoshutdown.sh")
}

# Set the command lines the pgrep mock sees, one per argument
mock_processes() {
    printf '%s\n' "$@" > "${TEST_TEMP_DIR}/processes"
}

teardown() {
    teardown_test_fixtures
}

@test "autoshutdown: exits with error when minecraft.env missing" {
    rm -f "${MINECRAFT_ENV}"
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"

    run bash "$SCRIPT"

    [ "$status" -eq 1 ]
    [[ "$output" == *"minecraft.env not readable"* ]]
}

@test "autoshutdown: exits with error when minecraftctl not found" {
    # Don't create minecraftctl mock
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"

    run bash "$SCRIPT"

    [ "$status" -eq 1 ]
    [[ "$output" == *"minecraftctl not found"* ]]
}

@test "autoshutdown: skips shutdown when SSH sessions exist" {
    create_mock "minecraftctl" 0 "There are 0 of a max of 20 players online"
    mock_processes \
        "sshd: /usr/sbin/sshd -D [listener] 0 of 10-100 startups" \
        "sshd-session: paul [priv]" \
        "sshd-session: paul@pts/0" \
        "-bash"

    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    # Should not create touch file or call poweroff
    [ ! -f "${STATE_DIR}/no_one_playing" ]
}

@test "autoshutdown: creates touch file on first zero-player check" {
    create_mock "minecraftctl" 0 "There are 0 of a max of 20 players online"
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"

    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    [ -f "${STATE_DIR}/no_one_playing" ]
    # poweroff should NOT be called on first check
    ! assert_mock_called_with "poweroff"
}

@test "autoshutdown: shuts down on second consecutive zero-player check" {
    create_mock "minecraftctl" 0 "There are 0 of a max of 20 players online"
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"

    # Create touch file to simulate first check already happened
    touch "${STATE_DIR}/no_one_playing"

    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    # Touch file should be removed
    [ ! -f "${STATE_DIR}/no_one_playing" ]
    # poweroff should be called
    assert_mock_called_with "poweroff"
}

@test "autoshutdown: removes touch file when players are online" {
    create_mock "minecraftctl" 0 "There are 5 of a max of 20 players online"
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"

    # Create touch file from previous check
    touch "${STATE_DIR}/no_one_playing"

    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    # Touch file should be removed
    [ ! -f "${STATE_DIR}/no_one_playing" ]
    # poweroff should NOT be called
    ! assert_mock_called_with "poweroff"
}

@test "autoshutdown: handles RCON failure gracefully" {
    create_mock "minecraftctl" 1 ""  # RCON fails
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"

    run bash "$SCRIPT"

    # Should treat as 0 players (COUNT defaults to 0)
    [ "$status" -eq 0 ]
}

@test "autoshutdown: parses player count correctly from various formats" {
    # Test with different player counts
    create_mock "minecraftctl" 0 "There are 12 of a max of 20 players online"
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"

    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    # Should NOT create touch file since players > 0
    [ ! -f "${STATE_DIR}/no_one_playing" ]
}

@test "autoshutdown: removes touch file when SSH session detected" {
    create_mock "minecraftctl" 0 "There are 0 of a max of 20 players online"
    mock_processes "sshd-session: paul@pts/0"

    # Create touch file
    touch "${STATE_DIR}/no_one_playing"

    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    # Touch file should be removed due to SSH session
    [ ! -f "${STATE_DIR}/no_one_playing" ]
}

@test "autoshutdown: logs which SSH sessions kept it up" {
    mock_processes "sshd-session: paul@pts/0" "sshd-session: ubuntu@pts/1"

    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    assert_mock_called_with "active SSH session(s): paul@pts/0 ubuntu@pts/1"
    ! assert_mock_called_with "poweroff"
}

@test "autoshutdown: skips shutdown for pre-9.8 OpenSSH session titles" {
    create_mock "minecraftctl" 0 "There are 0 of a max of 20 players online"
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"
    mock_processes "sshd: paul [priv]" "sshd: paul@pts/0"
    touch "${STATE_DIR}/no_one_playing"

    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    [ ! -f "${STATE_DIR}/no_one_playing" ]
    ! assert_mock_called_with "poweroff"
}

@test "autoshutdown: non-interactive SSH sessions don't prevent shutdown" {
    create_mock "minecraftctl" 0 "There are 0 of a max of 20 players online"
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"
    # The default process list from setup: listener, [priv] and notty only
    touch "${STATE_DIR}/no_one_playing"

    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    assert_mock_called_with "poweroff"
}

@test "autoshutdown: only sshd's own titles count as SSH sessions" {
    create_mock "minecraftctl" 0 "There are 0 of a max of 20 players online"
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"
    # A pts held by something other than sshd (detached tmux), and a command
    # line that merely contains the pattern
    mock_processes \
        "tmux new -s build" \
        "grep -E ^sshd(-session)?: [^ ]+@pts/" \
        "bash -c echo sshd-session: paul@pts/0"
    touch "${STATE_DIR}/no_one_playing"

    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    assert_mock_called_with "poweroff"
}

@test "autoshutdown: shuts down immediately when no minecraft services running" {
    # Create a mock that outputs nothing (not even a newline) to simulate no services
    cat > "${MOCK_BIN}/systemctl" << 'EOF'
#!/usr/bin/env bash
exit 0
EOF
    chmod +x "${MOCK_BIN}/systemctl"

    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    # poweroff should be called immediately
    assert_mock_called_with "poweroff"
}

@test "autoshutdown: cleans up touch file when no minecraft services running" {
    # Create a mock that outputs nothing (not even a newline) to simulate no services
    cat > "${MOCK_BIN}/systemctl" << 'EOF'
#!/usr/bin/env bash
exit 0
EOF
    chmod +x "${MOCK_BIN}/systemctl"

    # Create touch file from previous check
    touch "${STATE_DIR}/no_one_playing"

    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    # Touch file should be removed
    [ ! -f "${STATE_DIR}/no_one_playing" ]
    # poweroff should be called
    assert_mock_called_with "poweroff"
}

@test "autoshutdown: touch file lives in state dir, not on the data volume" {
    create_mock "minecraftctl" 0 "There are 0 of a max of 20 players online"
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"

    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    [ -f "${STATE_DIR}/no_one_playing" ]
    [ ! -e "${MINECRAFT_HOME}/no_one_playing" ]
}

@test "autoshutdown: creates state dir if RuntimeDirectory did not" {
    rmdir "${STATE_DIR}"
    create_mock "minecraftctl" 0 "There are 0 of a max of 20 players online"
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"

    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    [ -f "${STATE_DIR}/no_one_playing" ]
}

@test "autoshutdown: unwritable state dir counts as second check and shuts down" {
    # Regression: minecraft could not write to /srv/minecraft-server, `touch` failed
    # under set -e, and the box never shut down (13 silent failures in one boot).
    chmod 555 "${STATE_DIR}"
    create_mock "minecraftctl" 0 "There are 0 of a max of 20 players online"
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"

    run bash "$SCRIPT"

    chmod 755 "${STATE_DIR}"
    [ "$status" -eq 0 ]
    assert_mock_called_with "poweroff"
    assert_mock_called_with "Cannot write"
}

@test "autoshutdown: unexpected failure is logged with line number" {
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"
    # minecraftctl exists but the env file sources a failing command
    echo "false" >> "${MINECRAFT_ENV}"

    run bash "$SCRIPT"

    [ "$status" -ne 0 ]
    assert_mock_called_with "Unexpected failure at line"
}

@test "autoshutdown: skips shutdown while a world switch holds the lock" {
    create_mock "flock" 1 ""
    # No world running mid-switch: would otherwise power off at once
    cat > "${MOCK_BIN}/systemctl" << 'MOCK'
#!/usr/bin/env bash
exit 0
MOCK
    chmod +x "${MOCK_BIN}/systemctl"
    touch "${TEST_TEMP_DIR}/run/minecraft-switch.lock"
    touch "${STATE_DIR}/no_one_playing"

    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    assert_mock_called_with "flock -n 9"
    ! assert_mock_called_with "poweroff"
    [ ! -f "${STATE_DIR}/no_one_playing" ]
}

@test "autoshutdown: carries on when the switch lock is free" {
    create_mock "flock" 0 ""
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"
    create_mock "minecraftctl" 0 "There are 0 of a max of 20 players online"
    touch "${TEST_TEMP_DIR}/run/minecraft-switch.lock"

    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    [ -f "${STATE_DIR}/no_one_playing" ]
}

@test "autoshutdown: carries on without the lock file" {
    create_mock "flock" 1 ""
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"
    create_mock "minecraftctl" 0 "There are 0 of a max of 20 players online"

    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    ! assert_mock_called_with "flock"
    [ -f "${STATE_DIR}/no_one_playing" ]
}

@test "autoshutdown: skips shutdown while a console holds its lock" {
    # The switch lock (fd 9) is free; the console lock (fd 8) is held
    cat > "${MOCK_BIN}/flock" << 'MOCK'
#!/usr/bin/env bash
echo "$0 $@" >> "${TEST_TEMP_DIR}/mock_calls.log"
[[ "$*" == "-n 8" ]] && exit 1
exit 0
MOCK
    chmod +x "${MOCK_BIN}/flock"
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"
    create_mock "minecraftctl" 0 "There are 0 of a max of 20 players online"
    touch "${TEST_TEMP_DIR}/run/minecraft-switch.lock" "${TEST_TEMP_DIR}/run/minecraft-console.lock"
    touch "${STATE_DIR}/no_one_playing"

    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    assert_mock_called_with "Skipping shutdown: server console open"
    ! assert_mock_called_with "poweroff"
    ! assert_mock_called_with "minecraftctl"
    [ ! -f "${STATE_DIR}/no_one_playing" ]
}

@test "autoshutdown: rechecks the console lock before powering off" {
    # Free at the first check, held by the time of the poweroff decision
    cat > "${MOCK_BIN}/flock" << 'MOCK'
#!/usr/bin/env bash
echo "$0 $@" >> "${TEST_TEMP_DIR}/mock_calls.log"
if [[ "$*" == "-n 8" ]]; then
    n=$(grep -c -- "flock -n 8" "${TEST_TEMP_DIR}/mock_calls.log")
    [[ "$n" -ge 2 ]] && exit 1
fi
exit 0
MOCK
    chmod +x "${MOCK_BIN}/flock"
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"
    create_mock "minecraftctl" 0 "There are 0 of a max of 20 players online"
    touch "${TEST_TEMP_DIR}/run/minecraft-switch.lock" "${TEST_TEMP_DIR}/run/minecraft-console.lock"
    touch "${STATE_DIR}/no_one_playing"

    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    assert_mock_called_with "minecraftctl"
    assert_mock_called_with "Skipping shutdown: server console opened"
    ! assert_mock_called_with "poweroff"
    [ ! -f "${STATE_DIR}/no_one_playing" ]
}

@test "autoshutdown: powers off on the second idle check with no console" {
    create_mock "flock" 0 ""
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"
    create_mock "minecraftctl" 0 "There are 0 of a max of 20 players online"
    touch "${TEST_TEMP_DIR}/run/minecraft-switch.lock" "${TEST_TEMP_DIR}/run/minecraft-console.lock"
    touch "${STATE_DIR}/no_one_playing"

    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    [ "$(grep -c -- "flock -n 8" "${TEST_TEMP_DIR}/mock_calls.log")" -eq 2 ]
    assert_mock_called_with "poweroff"
}

@test "autoshutdown: carries on when no console holds its lock" {
    create_mock "flock" 0 ""
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"
    create_mock "minecraftctl" 0 "There are 0 of a max of 20 players online"
    touch "${TEST_TEMP_DIR}/run/minecraft-switch.lock" "${TEST_TEMP_DIR}/run/minecraft-console.lock"

    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    assert_mock_called_with "flock -n 8"
    [ -f "${STATE_DIR}/no_one_playing" ]
}

@test "autoshutdown: bounds the RCON call with timeout" {
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"
    create_mock "minecraftctl" 0 "There are 3 of a max of 20 players online"

    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    assert_mock_called_with "timeout 30 minecraftctl rcon send list"
    assert_mock_called_with "RCON reports 3 players online"
}

@test "autoshutdown: logs RCON auth failure and counts it as 0 players" {
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"
    # minecraftctl logs its error to stderr (zerolog console) and exits 1
    cat > "${MOCK_BIN}/minecraftctl" << 'EOF'
#!/usr/bin/env bash
echo "$0 $@" >> "${TEST_TEMP_DIR}/mock_calls.log"
echo 'ERR command failed error="failed to create RCON client: failed to connect to RCON at localhost:25575: rcon: authentication failed"' >&2
exit 1
EOF
    chmod +x "${MOCK_BIN}/minecraftctl"

    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    assert_mock_called_with "RCON auth failed"
    assert_mock_called_with "RCON reports 0 players online"
    [ -f "${STATE_DIR}/no_one_playing" ]
}

@test "autoshutdown: logs RCON timeout and counts it as 0 players" {
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"
    create_mock "minecraftctl" 0 "There are 5 of a max of 20 players online"
    create_mock "timeout" 124 ""

    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    assert_mock_called_with "RCON timed out"
    ! assert_mock_called_with "rcon send list"
    [ -f "${STATE_DIR}/no_one_playing" ]
}

@test "autoshutdown: skips shutdown while a map build runs" {
    # No world running and an idle marker from last time: would power off
    cat > "${MOCK_BIN}/systemctl" << 'MOCK'
#!/usr/bin/env bash
exit 0
MOCK
    chmod +x "${MOCK_BIN}/systemctl"
    mock_processes \
        "sshd: /usr/sbin/sshd -D [listener] 0 of 10-100 startups" \
        "/usr/local/bin/minecraftctl map build now default" \
        "/opt/unmined/unmined-cli web render --world /srv/minecraft-server/default/world"
    touch "${STATE_DIR}/no_one_playing"

    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    ! assert_mock_called_with "poweroff"
    assert_mock_called_with "map build/upload running: /usr/local/bin/minecraftctl map build now default"
    # A build isn't activity: the idle count carries on afterwards
    [ -f "${STATE_DIR}/no_one_playing" ]
}

@test "autoshutdown: skips shutdown while a scheduled map build runs" {
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"
    create_mock "minecraftctl" 0 "There are 0 of a max of 20 players online"
    for proc in \
        "/usr/local/bin/minecraftctl map build now default --schedule periodic" \
        "/usr/local/bin/minecraftctl map build now default --schedule daily"; do
        mock_processes "${proc}"
        touch "${STATE_DIR}/no_one_playing"
        rm -f "${TEST_TEMP_DIR}/mock_calls.log"

        run bash "$SCRIPT"

        [ "$status" -eq 0 ]
        ! assert_mock_called_with "poweroff"
        assert_mock_called_with "map build/upload running: ${proc}"
    done
}

@test "autoshutdown: powers off at the first idle check after a build" {
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"
    create_mock "minecraftctl" 0 "There are 0 of a max of 20 players online"
    # First idle check, then a build
    run bash "$SCRIPT"
    [ -f "${STATE_DIR}/no_one_playing" ]
    mock_processes "/usr/local/bin/minecraftctl map build now default"
    run bash "$SCRIPT"
    ! assert_mock_called_with "poweroff"

    # Build done, still nobody on
    mock_processes "sshd: /usr/sbin/sshd -D [listener] 0 of 10-100 startups"
    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    assert_mock_called_with "poweroff"
}

@test "autoshutdown: players who joined during a build reset the idle count" {
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"
    create_mock "minecraftctl" 0 "There are 2 of a max of 20 players online"
    touch "${STATE_DIR}/no_one_playing"

    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    ! assert_mock_called_with "poweroff"
    [ ! -f "${STATE_DIR}/no_one_playing" ]
}

@test "autoshutdown: skips shutdown while map manifests or the upload run" {
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"
    create_mock "minecraftctl" 0 "There are 0 of a max of 20 players online"
    for proc in \
        "/usr/local/bin/minecraftctl map manifest default --update-index" \
        "/bin/bash /usr/local/bin/backup-maps.sh default"; do
        mock_processes "${proc}"
        touch "${STATE_DIR}/no_one_playing"
        rm -f "${TEST_TEMP_DIR}/mock_calls.log"

        run bash "$SCRIPT"

        [ "$status" -eq 0 ]
        ! assert_mock_called_with "poweroff"
        ! assert_mock_called_with "rcon send list"
        assert_mock_called_with "map build/upload running"
    done
}

@test "autoshutdown: other map commands don't hold off shutdown" {
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"
    create_mock "minecraftctl" 0 "There are 0 of a max of 20 players online"
    mock_processes \
        "minecraftctl map build status default" \
        "journalctl -u minecraft-map-build@default -f" \
        "less backup-maps.sh.bak"
    touch "${STATE_DIR}/no_one_playing"

    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    assert_mock_called_with "poweroff"
}

@test "autoshutdown: skips shutdown while a world backup runs" {
    # No world running and an idle marker from last time: would power off
    cat > "${MOCK_BIN}/systemctl" << 'MOCK'
#!/usr/bin/env bash
exit 0
MOCK
    chmod +x "${MOCK_BIN}/systemctl"
    mock_processes \
        "sshd: /usr/sbin/sshd -D [listener] 0 of 10-100 startups" \
        "/usr/local/bin/minecraftctl backup create default" \
        "restic backup --tag default /srv/minecraft-server/default"
    touch "${STATE_DIR}/no_one_playing"

    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    ! assert_mock_called_with "poweroff"
    assert_mock_called_with "world backup running: /usr/local/bin/minecraftctl backup create default;restic backup"
    # A backup isn't activity: the idle count carries on afterwards
    [ -f "${STATE_DIR}/no_one_playing" ]
}

@test "autoshutdown: skips shutdown while backups are pruned, restored or rekeyed" {
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"
    create_mock "minecraftctl" 0 "There are 0 of a max of 20 players online"
    for proc in \
        "/usr/local/bin/minecraftctl backup create" \
        "/usr/local/bin/minecraftctl backup prune" \
        "minecraftctl backup restore 1a2b3c4d --target /tmp/restore" \
        "minecraftctl backup rotate-password --yes" \
        "/usr/local/bin/stop-gate --unit minecraft@default.service --min-uptime 300 -- /usr/local/bin/minecraftctl backup create default" \
        "restic forget --prune --keep-daily 7" \
        "/usr/local/bin/restic unlock"; do
        mock_processes "${proc}"
        touch "${STATE_DIR}/no_one_playing"
        rm -f "${TEST_TEMP_DIR}/mock_calls.log"

        run bash "$SCRIPT"

        [ "$status" -eq 0 ]
        ! assert_mock_called_with "poweroff"
        ! assert_mock_called_with "rcon send list"
        assert_mock_called_with "world backup running"
    done
}

@test "autoshutdown: powers off at the first idle check after a backup" {
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"
    create_mock "minecraftctl" 0 "There are 0 of a max of 20 players online"
    # First idle check, then a backup
    run bash "$SCRIPT"
    [ -f "${STATE_DIR}/no_one_playing" ]
    mock_processes "restic backup --tag default /srv/minecraft-server/default"
    run bash "$SCRIPT"
    ! assert_mock_called_with "poweroff"

    # Backup done, still nobody on
    mock_processes "sshd: /usr/sbin/sshd -D [listener] 0 of 10-100 startups"
    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    assert_mock_called_with "poweroff"
}

@test "autoshutdown: read-only backup commands don't hold off shutdown" {
    create_mock "systemctl" 0 "minecraft@world.service loaded active running"
    create_mock "minecraftctl" 0 "There are 0 of a max of 20 players online"
    mock_processes \
        "minecraftctl backup list default" \
        "minecraftctl backup stats" \
        "journalctl -u minecraft-world-backup@default -f" \
        "less /usr/local/bin/restic" \
        "vim restic.conf"
    touch "${STATE_DIR}/no_one_playing"

    run bash "$SCRIPT"

    [ "$status" -eq 0 ]
    assert_mock_called_with "poweroff"
}

mock_idle_systemd() {
    cat > "${MOCK_BIN}/systemctl" <<'MOCK'
#!/usr/bin/env bash
case "$1" in
  list-jobs) echo "${JOBS:-}" ;;
  list-units) echo "${WORLDS:-}" ;;
esac
MOCK
    chmod +x "${MOCK_BIN}/systemctl"
    export MC_MAP_BUILD_MODE=shutdown
    export WORLDS="minecraft@world.bak.service loaded active running Minecraft"
    create_mock "minecraftctl" 0 "There are 0 of a max of 20 players online"
    touch "${STATE_DIR}/no_one_playing"
}

@test "shutdown queues the idle job for the running world, then powers off on a later tick" {
    mock_idle_systemd
    run bash "$SCRIPT"
    [ "$status" -eq 0 ]
    [ "$(cat "${STATE_DIR}/idle-world")" = world.bak ]
    assert_mock_called_with "systemctl --no-block start minecraft-idle.service"
    ! assert_mock_called_with poweroff

    export WORLDS=""
    export JOBS="45 minecraft-idle.service start waiting"
    run bash "$SCRIPT"
    [ "$status" -eq 0 ]
    ! assert_mock_called_with poweroff
    unset JOBS
    run bash "$SCRIPT"
    [ "$status" -eq 0 ]
    assert_mock_called_with poweroff
}

@test "idle action stop keeps the host running after the world stops" {
    mock_idle_systemd
    export IDLE_ACTION=stop MC_MAP_BUILD_MODE=disabled
    run bash "$SCRIPT"
    [ "$status" -eq 0 ]
    assert_mock_called_with "systemctl --no-block start minecraft-idle.service"
    export WORLDS=""
    run bash "$SCRIPT"
    [ "$status" -eq 0 ]
    ! assert_mock_called_with poweroff
}

@test "local shutdown refuses to stop two worlds based on one player count" {
    mock_idle_systemd
    export WORLDS="$WORLDS"$'\nminecraft@second.service loaded active running Minecraft'
    run bash "$SCRIPT"
    [ "$status" -ne 0 ]
    ! assert_mock_called_with "start minecraft-idle.service"
    ! assert_mock_called_with poweroff
}

@test "offbox and disabled retain world backup protection without local rendering" {
    mock_idle_systemd
    for mode in offbox disabled; do
        export MC_MAP_BUILD_MODE="$mode"
        mock_processes "minecraftctl backup create world.bak"
        run bash "$SCRIPT"
        [ "$status" -eq 0 ]
        ! assert_mock_called_with poweroff
    done
    mock_processes "minecraftctl map build now other"
    run bash "$SCRIPT"
    [ "$status" -eq 0 ]
    assert_mock_called_with poweroff
    ! assert_mock_called_with "start minecraft-idle.service"
}
