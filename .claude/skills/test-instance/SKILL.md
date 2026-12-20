---
name: test-instance
description: Try a branch's server-side changes (packer scripts, systemd units, autoshutdown, minecraftctl) on the live test EC2 instance before merging - provision it over SSH with the null builder, then run pass/fail checks drawn from what the PR changes. Use when asked to test a PR or branch on the test instance/test server, to check systemd or script behaviour that bats can't, or to rerun these checks against other PRs.
---

# Test a branch on the test instance

Unit tests and bats can't tell you how systemd, java and autoshutdown actually
behave. This does: put the branch's scripts and minecraftctl on the test
instance, then check the behaviour the PR changes. Background and the reasons
behind each step are in `docs/test-instance.md`.

Only target the test instance. Set `TEST_HOST` to the test DNS name from
`infra/test/main.tf` and `SSH_KEY` to your test key path. Verify that the
profile, region and instance tag below match your test environment.

## 1. Plan the checks first

Read the PR diff and write down, before touching the box:

- which install scripts it touches (`packer/scripts/minecraft/install_*.sh`, plus
  the files each one installs) - these are what you provision;
- runtime state an install script doesn't refresh: a `tmpfiles.d` entry (needs
  `sudo systemd-tmpfiles --create <conf>`), a unit a running service was started
  under (restart the service), timers to re-enable;
- a list of checks, each with an observable pass/fail: a journal line, a
  `systemctl show -P` value, an exit status, a file's mode. Cover the normal
  path, the failure paths the PR handles (crash, wrong password, missing file),
  and anything the PR claims systemd does.

Show the user the list. Ask before starting the instance (it's their rule, even
for test), and say it will power itself off through autoshutdown afterwards.

## 2. Start it and trust the host key

```bash
export AWS_PROFILE=minecraft AWS_REGION=us-east-2
ID=$(aws ec2 describe-instances --filters "Name=tag:Name,Values=minecraft-test-server" \
  --query 'Reservations[0].Instances[0].InstanceId' --output text)
aws ec2 start-instances --instance-ids "$ID" && aws ec2 wait instance-running --instance-ids "$ID"
IP=$(aws ec2 describe-instances --instance-ids "$ID" --query 'Reservations[0].Instances[0].PublicIpAddress' --output text)
```

SSH is only allowed from the IPs in `infra/test/main.tf` (`ssh_cidr_blocks`);
compare with `curl -s https://checkip.amazonaws.com`. If yours isn't there, stop
and tell the user.

The host key changes with every AMI. Wait for DNS to show `$IP`, then compare
the SSHFP record with the live key before trusting it:

```bash
H=${TEST_HOST:?Set the test hostname}
# ed25519 (4) + SHA-256 (2) record; dig splits the hex, and ssh-keygen drops
# the base64 padding. No awk $N fields: skill arguments replace those.
echo "SHA256:$(dig +short SSHFP $H | grep '^4 2 ' | cut -d' ' -f3- | tr -d ' ' | xxd -r -p | base64 | tr -d =)"
ssh-keyscan -t ed25519 "$IP" 2>/dev/null | ssh-keygen -lf -     # SHA256:<same value>
ssh-keygen -R $H; ssh-keyscan -t ed25519 $H >> ~/.ssh/known_hosts
```

Then hold autoshutdown off: an idle box powers off within ~10 minutes, and only
an interactive SSH session (one with a pty) counts. Run this in the background
and remember its task id:

```bash
ssh -tt -i "${SSH_KEY:?}" -o ServerAliveInterval=30 ubuntu@$H 'sleep 5400' >/dev/null 2>&1
```

Use `S="ssh -i $SSH_KEY -o BatchMode=yes -o LogLevel=ERROR ubuntu@$H"`
for every other command.

## 3. Look before provisioning

The first minutes after a long stop are busy: catch-up timers run map renders,
restic backups of every world and S3 uploads at once, and on this t3.small that
has OOM-killed java. Check `uptime`, `free -m` and
`systemctl list-units --state=activating 'minecraft*'`, and wait for the load to
settle before checks that time things.

Note which worlds run: provisioning a unit file while its service runs leaves
that process under the old unit (see gotchas).

## 4. Provision

Build minecraftctl from the checkout (the box is amd64; `install_minecraftctl.sh`
would install the latest release instead):

```bash
cd minecraftctl && GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build \
  -ldflags "-X github.com/paul/minecraftctl/internal/version.Version=test-$(git rev-parse --short HEAD)" \
  -o "$SCRATCH/minecraftctl" ./cmd/minecraftctl
```

Then run the template from `packer/` (asdf only picks packer's version there),
passing the install scripts from step 1 and the runtime refreshes as `after`:

```bash
cd packer && packer build \
  -var "host=${TEST_HOST:?}" -var "private_key=${SSH_KEY:?}" \
  -var "repo=$(git rev-parse --show-toplevel)" \
  -var "minecraftctl=$SCRATCH/minecraftctl" \
  -var 'install_scripts=["minecraft/install_minecraft_service.sh","minecraft/install_autoshutdown.sh"]' \
  -var 'after=["sudo systemd-tmpfiles --create /etc/tmpfiles.d/minecraft-console-lock.conf"]' \
  ../.claude/skills/test-instance/test-instance.pkr.hcl
```

Check `minecraftctl --version` in the output says `test-<sha>`. For unit changes,
`sudo systemd-analyze verify <unit>` and `systemctl show -p <deps> <unit>` catch
wiring mistakes before anything runs. Restart services whose units changed.

## 5. Run the checks

One check per command, each printing its own verdict. Rules learned the hard way:

- **Time-box every wait.** `until <cond> || [ $(( $(date +%s) - S )) -gt 300 ]; do sleep 3; done`.
  A wait that can't end looks exactly like progress.
- **Anchor journal waits to a timestamp taken before the action:**
  `T=$(date "+%Y-%m-%d %H:%M:%S")` then `journalctl --since "$T"`. Never
  `--since -2min`: once the line is older than that, the loop never ends.
- **Guard PIDs.** `MainPID` is `0` while a unit is restarting, and `kill -9 0`
  kills your own session. `[ "$P" -gt 1 ] || { echo "no main pid"; exit 1; }`.
- **Long commands go to the background** (`run_in_background`); tell the user
  what you're waiting for and roughly how long, then read the output when it
  finishes. If they ask whether it's stuck, check the box's actual state, not
  just your command.
- **Use `systemctl stop --no-block`** or `timeout` around blocking stops, then
  watch `ActiveState`/`SubState`: a stop can take minutes (the stop-time backup
  and map build run in `ExecStopPost`).
- Read systemd's own lines too: `journalctl -u <unit> -o short-precise | grep -v 'java\['`
  shows "Scheduled restart job", "Stopped", "Failed with result".

A check that fails is a finding, not a flake: read the journal, explain the
cause, and propose the fix before changing anything. After a fix, re-provision
and rerun the failed check plus the ones next to it.

## 6. Report and clean up

Report each check as passed or failed with the line that shows it, then any
findings and fixes. Then stop the keep-alive task: with it gone, autoshutdown
powers the box off at its next check (within ~10 min idle, or ~5 if no world
runs). Don't stop the instance yourself unless the user asks.

## Gotchas

- **Unit installed under a running service:** java started under the old
  `minecraft@.service` has no stdin socket, and every `ExecStop`/`ExecStopPost`
  then fails with "Expected exactly one socket, got 0" until the world is
  restarted. Restart services whose units changed right after provisioning.
- **OOM after boot:** see step 3. An OOM kill mid-test is a real crash; use it
  if the PR touches crash handling, but don't mistake it for your change.
- **systemd can run `ExecStop` after java has already exited:** with `MAINPID`
  unset after a clean exit of its own, and with `MAINPID` still naming the dead
  process after an OOM kill. Stop logic must check the process is alive; test
  both cases if a PR touches it.
- **bats uses fd 3**; tests that open FIFOs or locks should use 6 and up.
- **Permissions:** the ubuntu user isn't in the minecraft group; use `sudo` or
  `sudo -u minecraft` for anything the services do.
