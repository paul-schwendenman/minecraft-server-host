#!/usr/bin/env bats
# Tests for minecraft-stop.sh (installed as /usr/local/libexec/minecraft/stop),
# the ExecStop of minecraft@.service.

load test_helper

setup() {
    setup_test_fixtures
    FIFO_DIR="${TEST_TEMP_DIR}/run/minecraft"
    FIFO="${FIFO_DIR}/default.stdin"
    mkdir -p "${FIFO_DIR}"

    # macOS has no timeout(1): log the call, then run the wrapped command
    cat > "${MOCK_BIN}/timeout" << 'EOF2'
#!/usr/bin/env bash
echo "$0 $@" >> "${TEST_TEMP_DIR}/mock_calls.log"
shift
exec "$@"
EOF2
    chmod +x "${MOCK_BIN}/timeout"
    create_mock "minecraftctl" 0 ""

    SCRIPT=$(wrap_script "${SCRIPTS_DIR}/minecraft/minecraft-stop.sh")
}

teardown() {
    teardown_test_fixtures
}

refute_mock_called_with() {
    ! grep -q "$1" "${TEST_TEMP_DIR}/mock_calls.log" 2>/dev/null
}

@test "stop: sends say, save-all and stop through the FIFO" {
    mkfifo "${FIFO}"
    cat "${FIFO}" > "${TEST_TEMP_DIR}/fifo.out" &
    reader=$!
    # Stands in for java: running when the stop starts
    sleep 1 &
    pid=$!

    run bash "$SCRIPT" default "$pid"
    wait "$reader"

    [ "$status" -eq 0 ]
    [ "$(cat "${TEST_TEMP_DIR}/fifo.out")" = "$(printf 'say SERVER SHUTTING DOWN. Saving map...\nsave-all\nstop')" ]
    [[ "$output" == *"through ${FIFO}"* ]]
    refute_mock_called_with "minecraftctl"
}

@test "stop: waits for the main process to exit" {
    mkfifo "${FIFO}"
    cat "${FIFO}" > /dev/null &
    sleep 2 &
    pid=$!

    run bash "$SCRIPT" default "$pid"

    [ "$status" -eq 0 ]
    ! kill -0 "$pid" 2>/dev/null
    [[ "$output" == *"default exited"* ]]
}

# A fake server reading the FIFO (held open like systemd holds it): it logs
# each line and exits (kills $pid) at the Nth stop it reads.
fake_server() {
    local exit_at_stop="$1"
    sleep 60 &
    pid=$!
    (
        exec 7<>"${FIFO}"
        stops=0
        while read -r line <&7; do
            echo "$line" >> "${TEST_TEMP_DIR}/fifo.out"
            if [[ "$line" == stop ]]; then
                stops=$((stops + 1))
                [[ "$stops" -ge "$exit_at_stop" ]] && kill "$pid"
            fi
        done
    ) &
    server=$!
}

@test "stop: asks again while java is still starting" {
    mkfifo "${FIFO}"
    # Still loading: the first stop is lost, the second one works
    fake_server 2

    STOP_RETRY_SECS=1 run bash "$SCRIPT" default "$pid"
    kill "$server" 2>/dev/null || true

    [ "$status" -eq 0 ]
    [ "$(grep -c '^stop$' "${TEST_TEMP_DIR}/fifo.out")" -eq 2 ]
    [ "$(grep -c '^save-all$' "${TEST_TEMP_DIR}/fifo.out")" -eq 1 ]
    [[ "$output" == *"asked again (1/6)"* ]]
    [[ "$output" == *"default exited"* ]]
}

@test "stop: gives up asking after STOP_MAX_RETRIES" {
    mkfifo "${FIFO}"
    # Never stops on request; exits on its own after 6s
    fake_server 99
    ( sleep 6; kill "$pid" ) &

    STOP_RETRY_SECS=1 STOP_MAX_RETRIES=2 run bash "$SCRIPT" default "$pid"
    kill "$server" 2>/dev/null || true

    [ "$status" -eq 0 ]
    [ "$(grep -c '^stop$' "${TEST_TEMP_DIR}/fifo.out")" -eq 3 ]
    [[ "$output" == *"default exited"* ]]
}

@test "stop: doesn't ask again over RCON" {
    sleep 3 &

    STOP_RETRY_SECS=1 run bash "$SCRIPT" default "$!"

    [ "$status" -eq 0 ]
    [ "$(grep -c '/minecraftctl rcon send stop$' "${TEST_TEMP_DIR}/mock_calls.log")" -eq 1 ]
    [[ "$output" != *"asked again"* ]]
}

@test "stop: falls back to RCON without the FIFO" {
    sleep 1 &
    run bash "$SCRIPT" default "$!"

    [ "$status" -eq 0 ]
    assert_mock_called_with "minecraftctl rcon send say SERVER SHUTTING DOWN. Saving map..."
    assert_mock_called_with "minecraftctl rcon send save-all"
    assert_mock_called_with "minecraftctl rcon send stop"
    [[ "$output" == *"over RCON"* ]]
}

@test "stop: falls back to RCON when the FIFO isn't a FIFO" {
    touch "${FIFO}"
    sleep 1 &

    run bash "$SCRIPT" default "$!"

    [ "$status" -eq 0 ]
    assert_mock_called_with "minecraftctl rcon send stop"
}

@test "stop: leaves it to SIGTERM when nothing works, without waiting" {
    create_mock "minecraftctl" 1 ""
    sleep 30 &
    pid=$!

    run bash "$SCRIPT" default "$pid"
    kill "$pid"

    [ "$status" -eq 0 ]
    [[ "$output" == *"leaving it to SIGTERM"* ]]
    # gives up at the first failed RCON command
    refute_mock_called_with "rcon send stop"
}

@test "stop: does nothing when java has already exited" {
    mkfifo "${FIFO}"
    # Held open with nothing reading, like systemd during an automatic restart
    exec 6<>"${FIFO}" || skip "can't open a FIFO read-write here"

    for mainpid in "" 999999; do
        run bash "$SCRIPT" default "$mainpid"
        [ "$status" -eq 0 ]
        [[ "$output" == *"nothing to stop"* ]]
    done
    exec 6<&-

    refute_mock_called_with "minecraftctl"
    refute_mock_called_with "timeout"
}

@test "stop: needs a world" {
    run bash "$SCRIPT"

    [ "$status" -eq 2 ]
}
