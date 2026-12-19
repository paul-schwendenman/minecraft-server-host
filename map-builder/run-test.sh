#!/usr/bin/env bash
# Read the test module's JSON output on stdin. No access to the live maps prefix.
set -euo pipefail
if [[ $# -lt 3 ]]; then
  echo "Usage: $0 WORLD SNAPSHOT RUN [--all-snapshot] [--webp] < task.json" >&2
  exit 2
fi
settings=$(cat)
cluster=$(jq -er .cluster <<<"$settings")
task=$(jq -er .task <<<"$settings")
bucket=$(jq -er .bucket <<<"$settings")
network=$(jq -ce .network <<<"$settings")
logs=$(jq -er .logs <<<"$settings")
command=("$1" "$2" --publish "$bucket" --run "$3")
shift 3
for option in "$@"; do
  case "$option" in
    --all-snapshot|--webp) command+=("$option") ;;
    *) echo "Unknown option: $option" >&2; exit 2 ;;
  esac
done
overrides=$(jq -cn --args '{containerOverrides:[{name:"builder",command:$ARGS.positional}]}' -- "${command[@]}")
response=$(aws ecs run-task --cluster "$cluster" --task-definition "$task" \
  --capacity-provider-strategy capacityProvider=FARGATE_SPOT,weight=1 \
  --network-configuration "$network" --overrides "$overrides" --output json)
if ! arn=$(jq -er '.tasks[0].taskArn' <<<"$response"); then
  jq '.failures' <<<"$response" >&2
  exit 1
fi
echo "Started $arn"
echo "Logs: $logs map/builder/${arn##*/}"
while true; do
  result=$(aws ecs describe-tasks --cluster "$cluster" --tasks "$arn" --output json)
  status=$(jq -er '.tasks[0].lastStatus' <<<"$result")
  if [[ "$status" == STOPPED ]]; then break; fi
  sleep 15
done
jq '.tasks[0] | {capacityProviderName,startedAt,stoppedAt,stoppedReason,containers:[.containers[]|{exitCode,reason}]}' <<<"$result"
aws logs get-log-events --log-group-name "$logs" --log-stream-name "map/builder/${arn##*/}" \
  --no-paginate --limit 100 --query 'events[].message' --output json | jq -r '.[]'
jq -e '.tasks[0].containers[0].exitCode == 0' <<<"$result" >/dev/null
