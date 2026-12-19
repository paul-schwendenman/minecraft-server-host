#!/usr/bin/env bats
load test_helper

setup() {
    setup_test_fixtures
    create_mock minecraftctl 0 ""
    create_mock backup-maps.sh 0 ""
    create_mock chown 0 ""
    create_mock aws 0 ""
    cat > "$MOCK_BIN/systemctl" <<'MOCK'
#!/usr/bin/env bash
echo "$0 $*" >> "$TEST_TEMP_DIR/mock_calls.log"
if [[ $1 == list-unit-files ]]; then
    echo "minecraft-map-build@foo.timer enabled enabled"
    echo "minecraft-map-backup@foo.timer enabled enabled"
fi
MOCK
    chmod +x "$MOCK_BIN/systemctl"
    export MC_MAP_BUILD_MODE=shutdown
    mkdir -p "$MINECRAFT_HOME/foo" "$TEST_TEMP_DIR/var/www"
    touch "$MINECRAFT_HOME/foo/map-config.yml"
    echo foo > "$STATE_DIR/idle-world"
    IDLE=$(wrap_script "$SCRIPTS_DIR/minecraft/autoshutdown/minecraft-idle.sh")
    SETUP=$(wrap_script "$SCRIPTS_DIR/minecraft/user-data/setup-maps.sh")
    UPLOAD=$(wrap_script "$SCRIPTS_DIR/minecraft/maps/backup-maps.sh")
}

teardown() {
    teardown_test_fixtures
}

@test "offbox and disabled turn off Caddy and remove previous map timers only" {
    for mode in offbox disabled; do
        run bash "$SETUP" "$mode" false false
        [ "$status" -eq 0 ]
        grep -q "^MC_MAP_BUILD_MODE=$mode$" "$TEST_TEMP_DIR/etc/minecraft-maps.env"
        assert_mock_called_with 'disable --now minecraft-map-build@foo.timer'
        assert_mock_called_with 'disable --now minecraft-map-backup@foo.timer'
        assert_mock_called_with 'disable --now caddy'
        ! assert_mock_called_with 'minecraft-world-backup'
        [ ! -d "$MINECRAFT_HOME/maps" ]
    done
}

@test "local maps enable Caddy only when requested" {
    run bash "$SETUP" shutdown false true
    [ "$status" -eq 0 ]
    assert_mock_called_with 'disable --now caddy'
    ! assert_mock_called_with 'enable --now caddy'
    run bash "$SETUP" shutdown true false
    [ "$status" -eq 0 ]
    assert_mock_called_with 'enable --now caddy'
    [ -L "$TEST_TEMP_DIR/var/www/map" ]
}

@test "invalid mode and incompatible serving settings fail before changes" {
    run bash "$SETUP" disabled true false
    [ "$status" -ne 0 ]
    run bash "$SETUP" typo
    [ "$status" -ne 0 ]
    [ ! -e "$TEST_TEMP_DIR/etc/minecraft-maps.env" ]
}

@test "idle maps build and index locally without AWS" {
    run bash "$IDLE"
    [ "$status" -eq 0 ]
    assert_mock_called_with 'minecraftctl map build now foo'
    assert_mock_called_with 'minecraftctl map manifest foo --update-index'
    ! assert_mock_called_with backup-maps.sh
}

@test "only a successful local build can upload" {
    export MC_MAP_BUCKET=bucket MC_UPLOAD_SHUTDOWN_MAPS=true
    create_mock minecraftctl 1 ""
    run bash "$IDLE"
    [ "$status" -ne 0 ]
    ! assert_mock_called_with backup-maps.sh
    create_mock minecraftctl 0 ""
    run bash "$IDLE"
    [ "$status" -eq 0 ]
    assert_mock_called_with 'backup-maps.sh foo --keep-existing'
}

@test "idle uploads leave older keys intact" {
    export MC_MAP_BUCKET=bucket
    mkdir -p "$TEST_TEMP_DIR/var/www/map/foo"
    run bash "$UPLOAD" foo --keep-existing
    [ "$status" -eq 0 ]
    assert_mock_called_with 'aws s3 sync'
    ! assert_mock_called_with ' --delete'
}

@test "idle upload for a world named all only syncs that world" {
    export MC_MAP_BUCKET=bucket
    mkdir -p "$TEST_TEMP_DIR/var/www/map/all" "$TEST_TEMP_DIR/var/www/map/foo"
    run bash "$UPLOAD" all --keep-existing
    [ "$status" -eq 0 ]
    assert_mock_called_with 's3://bucket/maps/all/'
    ! assert_mock_called_with 's3://bucket/maps/foo/'
}

@test "no idle render for offbox, disabled, or missing config" {
    for mode in offbox disabled; do
        MC_MAP_BUILD_MODE="$mode" run bash "$IDLE"
        [ "$status" -eq 0 ]
    done
    echo absent > "$STATE_DIR/idle-world"
    run bash "$IDLE"
    [ "$status" -eq 0 ]
    ! assert_mock_called_with "minecraftctl map"
}

@test "starting a world conflicts with the bounded idle job" {
    grep -q '^Conflicts=minecraft-idle.service' "$SCRIPTS_DIR/minecraft/minecraft@.service"
    grep -q '^After=.*minecraft-idle.service' "$SCRIPTS_DIR/minecraft/minecraft@.service"
    grep -q '^TimeoutStartSec=6h' "$SCRIPTS_DIR/minecraft/autoshutdown/minecraft-idle.service"
}

@test "idle renderer refuses to run beside an active world" {
    create_mock systemctl 0 "minecraft@foo.service loaded active running"
    run bash "$IDLE"
    [ "$status" -ne 0 ]
    ! assert_mock_called_with "minecraftctl map"
}
