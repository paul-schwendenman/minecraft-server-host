# Testing a branch on the test instance

Bats and Go tests check scripts and code in isolation. They can't show how
systemd orders units, what java does with its stdin, or whether a crash still
restarts a world. For changes to `packer/scripts`, systemd units, autoshutdown
or minecraftctl's server-side commands, try the branch on the test instance
before merging. The `test-instance` skill (`.claude/skills/test-instance/`)
walks Claude through the same steps.

The server console PR (#217) was tested this way. It found two bugs no unit
test could: `BindsTo=` on the stdin socket cancelled `Restart=` after a crash,
and a stop sent while a world was still booting was lost, hanging the stop for
5 minutes.

## How it works

Set `TEST_HOST` to your test DNS name (for example, `test.minecraft.example.com`) and `SSH_KEY` to the absolute path of its SSH key.
Instead of baking a new AMI, the branch is copied onto it over SSH with
Packer's null builder:

- `scripts/` goes to `/tmp/scripts`, where every install script reads from;
- a minecraftctl built from the branch replaces `/usr/local/bin/minecraftctl`
  (`install_minecraftctl.sh` would fetch the latest release instead);
- only the install scripts the branch touches are run.

`.claude/skills/test-instance/test-instance.pkr.hcl` does this without editing
`packer/ssh.pkr.hcl`: the install scripts and any follow-up commands are
variables. Changes land on the instance's root volume, so they survive a stop
and start but not a Terraform replacement. Provisioning again from `master`
puts it back.

## Steps

1. **Plan the checks.** From the diff: which install scripts to run, what
   runtime state they don't refresh (tmpfiles entries, services started under
   an old unit), and a list of checks, each with a pass/fail you can see in the
   journal or `systemctl show`. Include the failure paths, not just the happy
   one.
2. **Start the instance** (`AWS_PROFILE=minecraft`, us-east-2, tag
   `Name=minecraft-test-server`). SSH is only open to the IPs in
   `infra/test/main.tf`.
3. **Check the host key** against the SSHFP record before trusting it; it
   changes with every AMI:
   `dig +short SSHFP "$TEST_HOST" | grep '^4 2 ' | cut -d' ' -f3- | tr -d ' ' | xxd -r -p | base64 | tr -d =`
   should match the SHA256 fingerprint `ssh-keyscan ... | ssh-keygen -lf -`
   prints.
4. **Hold off autoshutdown** with an interactive session
   (`ssh -tt ... 'sleep 5400'`). Only sessions with a pty count, so the
   provisioning and check commands don't.
5. **Let it settle.** After a long stop, catch-up timers run map renders,
   backups of every world and S3 uploads together; on a t3.small that has
   OOM-killed java within minutes of boot.
6. **Provision** (from `packer/`):

   ```bash
   GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o /tmp/mc/minecraftctl ./cmd/minecraftctl   # in minecraftctl/
   packer build \
     -var "host=${TEST_HOST:?}" -var "private_key=${SSH_KEY:?}" \
     -var "repo=$(git rev-parse --show-toplevel)" \
     -var "minecraftctl=/tmp/mc/minecraftctl" \
     -var 'install_scripts=["minecraft/install_minecraft_service.sh"]' \
     -var 'after=["sudo systemctl restart minecraft@default"]' \
     ../.claude/skills/test-instance/test-instance.pkr.hcl
   ```

   Restart any service whose unit changed (see below).
7. **Run the checks**, one command each, every wait time-boxed.
8. **Clean up** by ending the interactive session. Autoshutdown powers the box
   off at its next idle check.

## Things that bit us

- **A unit installed under a running service.** The process keeps the old
  unit's setup. When `minecraft@.service` gained a stdin socket, the running
  world's `ExecStop` and `ExecStopPost` failed with "Expected exactly one
  socket, got 0" until it was restarted.
- **Waits that never end.** `journalctl --since -2min` in a wait loop hangs once
  the line is older than two minutes. Take a timestamp before the action and
  use `--since "$T"`, and give every loop a deadline.
- **`MainPID` is 0 while a unit restarts**, and `kill -9 0` kills the shell that
  ran it. Check the PID first.
- **systemd can run `ExecStop` after java has already exited**: with `MAINPID`
  unset after a clean exit of its own, and with `MAINPID` still naming the dead
  process after an OOM kill. Stop logic has to check the process is alive, and
  both cases are worth testing.
- **Blocking stops take minutes**: the stop-time backup and map build run in
  `ExecStopPost`. Use `systemctl stop --no-block` or `timeout` and watch
  `ActiveState`.
- **The ubuntu user isn't in the minecraft group.** Use `sudo -u minecraft` to
  act as the services do.
