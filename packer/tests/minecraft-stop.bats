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

    run bash "$SCRIPT" default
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

@test "stop: falls back to RCON without the FIFO" {
    run bash "$SCRIPT" default

    [ "$status" -eq 0 ]
    assert_mock_called_with "minecraftctl rcon send say SERVER SHUTTING DOWN. Saving map..."
    assert_mock_called_with "minecraftctl rcon send save-all"
    assert_mock_called_with "minecraftctl rcon send stop"
    [[ "$output" == *"over RCON"* ]]
}

@test "stop: falls back to RCON when the FIFO isn't a FIFO" {
    touch "${FIFO}"

    run bash "$SCRIPT" default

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

@test "stop: needs a world" {
    run bash "$SCRIPT"

    [ "$status" -eq 2 ]
}
