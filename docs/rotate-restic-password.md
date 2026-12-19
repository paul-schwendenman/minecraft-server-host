# Rotating the restic backup password

The `restic_password` Terraform variable is the encryption password for the world
backup repository (`s3:s3.us-east-2.amazonaws.com/minecraft-<env>-backups`). On a
new data volume, user_data (`infra/modules/mc_stack/main.tf`) writes it to
`/etc/minecraft.env`; it's read by `minecraftctl backup ...`.

**Do not just change the variable.** The password unlocks the existing repository,
so changing only the variable makes every existing backup unreadable. Rotate it in
the repo first (add a new key, verify, remove the old one), then update Terraform.

Restic keeps passwords as key slots that all unlock the same master key. Rotating
adds and removes slots. Nothing is re-encrypted.

## On the server: `minecraftctl backup rotate-password`

> **Needs a minecraftctl newer than v0.10.0.** Up to v0.10.0 it replaces the
> `/etc/minecraft.env` symlink with a plain file, so the next instance gets the old
> password back. v0.10.1 has the fix, but it isn't verified on test yet (see
> [todo.md](todo.md)); until then, use the manual steps on prod. Check the server's
> version with `minecraftctl --version`.

With the instance running, the command does the repo and env-file part:

```bash
ssh <instance>
sudo minecraftctl backup rotate-password --dry-run   # see the steps
sudo minecraftctl backup rotate-password             # asks before starting
```

It adds a key for a new random password, verifies it (`restic key list` +
`restic check` with the new password), copies `/etc/minecraft.env` to
`/etc/minecraft.env.bak`, rewrites its `RESTIC_PASSWORD` line, removes the old
key, and prints the new password once. If verification fails it leaves both keys
and the env file alone and prints how to remove the new key. Then do
[Update Terraform](#update-terraform) (tfvars stays manual) and delete
`/etc/minecraft.env.bak`. Skip [Update the server](#update-the-server): the env
file is already updated.

The manual steps below are the fallback (e.g. the instance won't start, or you
want to rotate from a laptop with the instance stopped).

## Manual rotation: prerequisites

- `restic` installed locally (`brew install restic`; the AMI ships 0.18.1)
- AWS credentials with read/write on the backups bucket
- The current password (`infra/<env>/terraform.tfvars`)
- The instance is **stopped**, so no backup runs during the rotation. Its env file
  still has the old password, so [update it](#update-the-server) as soon as the
  instance is next up

## Steps

Replace `prod` with `test` for the test environment.

```bash
export AWS_REGION=us-east-2
export RESTIC_REPOSITORY=s3:s3.us-east-2.amazonaws.com/minecraft-prod-backups

# Generate the new password into a private file (keeps it out of shell history)
umask 077
openssl rand -hex 32 > /tmp/restic-new.pw

# Authenticate with the OLD password
read -rs -p "old password: " RESTIC_PASSWORD; export RESTIC_PASSWORD

# 1. List keys; note the ID of the current one (marked with *)
restic key list

# 2. Add the new key
restic key add --new-password-file /tmp/restic-new.pw

# 3. Verify the NEW password works BEFORE removing anything
unset RESTIC_PASSWORD
export RESTIC_PASSWORD_FILE=/tmp/restic-new.pw
restic key list          # should show two keys
restic check

# 4. Remove the old key (restic refuses to remove the key you authenticated with)
restic key remove <OLD_KEY_ID>
restic key list          # should show one key
```

Shortcut: `restic key passwd --new-password-file /tmp/restic-new.pw` does the add and
remove in one step (run it authenticated with the old password), but you still
should run the verify step afterward.

## Update Terraform

1. Copy the new password from `/tmp/restic-new.pw` into a password manager.
2. Set `restic_password` in `infra/<env>/terraform.tfvars` (gitignored) to the new value.
3. `cd infra/<env> && terraform plan`. The only difference from before should be
   the user_data on `module.mc_stack.aws_instance.minecraft`, which is folded
   into any planned instance replacement.
4. Apply when convenient. This does **not** change the password on the server:
   it only sets the value a server with an empty data volume would start with.

## Update the server

`/etc/minecraft.env` is a symlink to `/srv/minecraft-server/minecraft.env` on the
data volume, which outlives the instance. `setup-env.sh` reuses that file, and
user_data skips `RESTIC_PASSWORD` when it's already set, so **even a replaced
instance keeps the old password** until you edit the file:

```bash
ssh <instance>
sudoedit /srv/minecraft-server/minecraft.env   # set RESTIC_PASSWORD=<new password>
```

Edit the real file, not the symlink, so the link stays in place. Backups that run
before the edit fail (including the catch-up ones at boot); the next ones work.

When [the check below](#verify-on-the-server) passes, delete the local copy:
`shred -u /tmp/restic-new.pw` (or `rm -P` on macOS).

## Verify on the server

```bash
ssh <instance>
minecraftctl backup list
minecraftctl backup check
```

Both should succeed with the new password.

## Gotchas

- **Never remove the old key until the new one is verified** (step 3). If every
  valid password is lost, the backups cannot be recovered.
- **Replacing the instance doesn't update the password.** The env file is on the
  data volume. Edit it by hand, or backups keep failing with the old password.
- **Keep tfvars in step anyway.** A server with a new, empty data volume takes its
  password from there.
- **Still exposed elsewhere.** The password sits in user_data
  (readable via `ec2:DescribeInstanceAttribute`) and in `terraform.tfstate` /
  `terraform.tfstate.backup` (local, gitignored). A later apply overwrites the
  `.backup`. Moving the secret to SSM Parameter Store or Secrets Manager,
  fetched by the instance role at boot, would remove this.
- **Test uses its own variable.** `infra/test` has a separate `restic_password`.
  If it reuses the prod value, rotate that repo too.
