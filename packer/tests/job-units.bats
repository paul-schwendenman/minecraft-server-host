#!/usr/bin/env bats
# Background job units must have a finite time limit: autoshutdown waits for
# them, so a hung job would otherwise keep the instance up forever.

load test_helper

JOB_UNITS=(
    minecraft/maps/minecraft-map-build@.service
    minecraft/maps/minecraft-map-build-daily@.service
    minecraft/maps/minecraft-map-backup@.service
    minecraft/maps/minecraft-map-backup.service
    minecraft/worlds/minecraft-world-backup@.service
    minecraft/worlds/minecraft-world-backup.service
    minecraft/worlds/minecraft-world-prune.service
)

@test "job units: each has a finite TimeoutStartSec" {
    for unit in "${JOB_UNITS[@]}"; do
        run grep -E '^TimeoutStartSec=[0-9]+(min|h)$' "${SCRIPTS_DIR}/${unit}"
        [ "$status" -eq 0 ] || { echo "no finite TimeoutStartSec in ${unit}"; return 1; }
    done
}

@test "job units: oneshot units don't rely on RuntimeMaxSec" {
    # RuntimeMaxSec= has no effect on Type=oneshot
    for unit in "${JOB_UNITS[@]}"; do
        grep -q '^Type=oneshot' "${SCRIPTS_DIR}/${unit}" || { echo "${unit} isn't oneshot"; return 1; }
        if grep -q '^RuntimeMaxSec=' "${SCRIPTS_DIR}/${unit}"; then
            echo "${unit} sets RuntimeMaxSec=, which oneshot ignores"
            return 1
        fi
    done
}

@test "job units: every unit autoshutdown waits for is listed here" {
    # A new job unit under maps/ or worlds/ should get a limit too
    run bash -c "cd '${SCRIPTS_DIR}' && ls minecraft/maps/*.service minecraft/worlds/*.service | sort"
    [ "$status" -eq 0 ]
    [ "$output" = "$(printf '%s\n' "${JOB_UNITS[@]}" | sort)" ]
}
