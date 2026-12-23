Minecraft Packer Build
======================

This directory defines the Packer configuration and provisioning scripts
for building the base Minecraft AMI.

The AMI contains all dependencies and helper scripts required to run and
manage one or more Minecraft worlds.

Architecture Overview
---------------------

The diagram shows a legacy host. The shared AMI ships with Caddy disabled.
First boot enables it on legacy hosts or when ``shutdown`` mode has
``serve_local_maps`` enabled. Explicit map modes disable the map timers
and keep world backups active.

::

   +------------------+        +---------------------+
   |   Terraform      |        |   Packer Build      |
   | (launch AMI,     |        | (base.pkr.hcl ->    |
   |  user_data)      |        |  minecraft.pkr.hcl) |
   +--------+---------+        +----------+----------+
            |                             |
            v                             v
   +----------------------------------------------+
   |                EC2 Instance                  |
   |----------------------------------------------|
   |  Boot (user_data, then systemd):             |
   |   - mount-ebs / setup-env / setup-maps       |
   |   - create-world.sh (create or register)     |
   |   - minecraft-active.service (start world)   |
   |   - dyndns.service (Route53 records)         |
   |                                              |
   |  Per world:                                  |
   |   - minecraft@<world>.service                |
   |   - minecraft-map-build@<world>.timer        |
   |   - minecraft-world-backup@<world>.timer     |
   |   - minecraft-map-backup@<world>.timer       |
   |                                              |
   |  Host:                                       |
   |   - autoshutdown.timer                       |
   |   - minecraftctl (world/map/backup/rcon CLI) |
   |                                              |
   |  Dependencies:                               |
   |   - OpenJDK 25, uNmINeD CLI, restic,         |
   |     AWS CLI, Caddy                           |
   +----------------------------------------------+
                      |
                      v
              +-----------------+
              |   Caddy Server  |
              | (serves maps at |
              |  /var/www/map)  |
              +-----------------+

World data lives on a separate EBS volume mounted at ``/srv/minecraft-server``
(one directory per world). It outlives AMI rebuilds; the root volume, and with
it every ``systemctl enable``, is replaced with each new AMI.

Which world runs
~~~~~~~~~~~~~~~~
Only one world runs at a time: every world uses port 25565 and RCON 25575.
Worlds are **not** enabled at boot one by one. ``minecraft-active.service``
reads the instance's ``ActiveWorld`` tag from instance metadata once
cloud-init has finished and starts that world with ``minecraftctl world
switch``. The control lambda sets the tag (``POST /start?world=<name>`` on a
stopped server, ``POST /switch?world=<name>`` on a running one); see
``docs/plans/world-switching-plan.md``.

If the tag is missing, or the world can't start or doesn't come up, it falls
back to ``MC_DEFAULT_WORLD`` from ``/etc/minecraft.env`` (Terraform's
``world_name``, usually ``default``). A world can start when its directory has:

- ``eula.txt`` with ``eula=true``
- ``server.properties`` with ``enable-rcon=true`` (autoshutdown, the
  health check and ``world switch`` talk to the server over RCON;
  ``ExecStop`` uses it only when the stdin FIFO is unavailable)
- ``server.jar`` pointing to a jar that exists in ``/opt/minecraft/jars/``

``world/level.dat`` isn't required: Minecraft writes it on a world's first
start. Check the log with ``journalctl -u minecraft-active``.

While the server runs, ``minecraft-world-watch.timer`` checks the tag every
minute. When the tag *changes* (the maps app's **Play** on a running, empty
server), it runs ``minecraftctl world switch <tag>``. It never forces: with
players online the switch is refused and retried a minute later. A world that
can't start or doesn't come up isn't retried until the tag changes again.
``/run/minecraft-world-tag`` holds the last tag value acted on (boot writes it
too). Check the log with ``journalctl -t minecraft-world-watch``.

To switch worlds on a running server over SSH, use ``sudo minecraftctl world
switch <name>``: it refuses while players are online (``--force`` warns them
and switches anyway), and goes back to the previous world if the new one
doesn't come up. The watcher only acts on tag changes, so the switch lasts
until the tag changes or the next boot, when the tag wins again.
``world start`` refuses while another world is running.

Included Tools & Scripts
------------------------

System Components
~~~~~~~~~~~~~~~~~
- **Java (OpenJDK 25)**: required for modern Minecraft server versions.
- **Minecraft server jars**: every version listed in
  ``minecraft_jars.auto.pkrvars.hcl``, in ``/opt/minecraft/jars/``. Each world's
  ``server.jar`` is a symlink to one of them.
- **minecraftctl**: Go CLI for worlds, maps, backups and RCON (see
  ``minecraftctl/README.md``). Scripts and units call it rather than using an
  RCON client directly.
- **uNmINeD CLI**: world map renderer (downloaded at build time from an S3
  mirror, since unmined.net only publishes a rolling "-dev" build with no
  stable URL to pin against; see ``unmined.auto.pkrvars.hcl`` and
  ``docs/unmined-cli/`` below).
- **restic**: world backups to the environment's S3 backup bucket.
- **AWS CLI**: map uploads and Route53 updates.
- **Caddy**: lightweight web server used to serve rendered maps.
- **mcstatus**, **nbtlib**: Python tools for server status and world data.

Systemd Units
~~~~~~~~~~~~~
- **minecraft@.service**: template unit for running a Minecraft world
  (one world = one unit). Its stdin is a FIFO,
  ``/run/minecraft/<world>.stdin``, from **minecraft@.socket**, which it
  starts and which stops or restarts with it (``PartOf=``; not ``BindsTo=``,
  which would cancel ``Restart=`` after a crash). Lines written there (group
  ``minecraft``) reach the server as if typed at its console;
  ``minecraftctl console --via fifo`` uses it. ``ExecStop`` runs ``stop``
  (below). A drop-in
  (``minecraft@.service.d/minecraft-world-backup.conf``) takes a restic
  snapshot of the world when it stops, except after a failed start that ran
  under 5 minutes (see ``stop-gate``). That backup is best-effort:
  it waits only ``1m`` for the restic lock (``MC_RESTIC_RETRY_LOCK``), so a
  running prune can't hold up a world switch or poweroff. If it gives up, the
  world's daily timer backup catches up. The drop-in also sets
  ``TimeoutStopSec=5min``, which systemd applies to each stop command
  separately. In shutdown mode, ``minecraft-idle.service`` handles the
  optional upload after the stop completes.
- **minecraft-active.service**: starts the world named by the ``ActiveWorld``
  tag at boot (see above).
- **minecraft-world-watch.timer** / **.service**: every minute, switches
  worlds when the ``ActiveWorld`` tag changes (see above).
- **autoshutdown.timer** / **autoshutdown.service**: every 5 minutes; powers
  the instance off when no world is running, or after two checks with no
  players. An interactive SSH session, a ``minecraftctl world switch`` in
  progress (it holds ``/run/minecraft-switch.lock``), or an open
  ``minecraftctl console`` (each holds ``/run/minecraft-console.lock``
  shared), skips shutdown.
- **minecraft-idle.service**: in shutdown mode, the idle check starts this
  job to stop the world, wait for its backup, render and optionally upload.
  Starting a world cancels the job. The next idle check powers off once the
  job finishes, fails or reaches its six-hour limit. Set ``IDLE_ACTION=stop``
  in ``/etc/minecraft.env`` to leave the machine running with Minecraft stopped.
  Inspect the job with ``journalctl -u minecraft-idle.service``.
- **minecraft-map-build@.timer** / **.service** (legacy only): renders a world's maps 5
  minutes after the world starts, then every 15 minutes while it runs. The
  timer requires the world's ``minecraft@`` unit, so it's enabled per world but never started on its own.
  The service runs ``minecraftctl map build now <world> --schedule periodic``
  then ``minecraftctl map manifest <world> --update-index``. It builds only
  maps whose ``schedule`` in ``map-config.yml`` is ``periodic`` (the default).
  Each successful build starts ``minecraft-map-backup@`` to upload the maps.
- **minecraft-map-backup@.timer** / **.service** (legacy only): uploads a world's rendered
  maps to S3, after each build and twice a day.
- **minecraft-world-backup@.timer** / **.service**: daily restic snapshot of
  a world's ``world/`` directory and its readable, regular ``map-config.yml``
  when present. The stop hook above uses the same backup command.
  Snapshots are recorded under host ``minecraft`` rather than the
  instance's hostname, and the backup units share a restic cache in
  ``/var/cache/restic``.
- **minecraft-world-backup.timer** / **.service**: weekly (Sunday 03:30)
  ``minecraftctl backup create`` of every world, which also covers the
  other configs such as ``server.properties`` and ``ops.json``. Enabled in the AMI.
- **minecraft-world-prune.timer** / **.service**: weekly (Sunday 04:00)
  ``minecraftctl backup prune``. Enabled in the AMI.
- **minecraft-map-backup.timer**: a weekly upload of every world's maps.
  Installed but not enabled.
- **minecraft-map-build-daily@.timer** (legacy only): a daily map build, enabled per world
  by ``world create`` / ``world register``. It runs
  ``minecraft-map-build-daily@.service``, which is the same as
  ``minecraft-map-build@.service`` but passes ``--schedule daily``, so it also
  builds maps whose ``schedule`` is ``daily``. It is deliberately not
  ``Persistent=true``: the server is off most days, so a catch-up run would
  start a build at nearly every boot. It only fires if the server is up at
  midnight; otherwise daily maps are built by hand.
- **dyndns.service**: updates the Route53 A, AAAA and SSHFP records at boot.
- **minecraft-health.service**: one-off health check
  (``mc-healthcheck.sh``); run it by hand.

The backup and prune timers are ``Persistent=true``, and the instance is
usually off at their scheduled times, so missed runs catch up at boot.
``RandomizedDelaySec`` spreads those catch-up runs out over the first few
minutes. Prune takes restic's exclusive lock, so it gets a longer delay, and
the backup services are ``Before=`` it, which orders a prune queued at the
same time after them. A backup that fires while prune is already running
waits for the lock instead of failing: ``minecraftctl`` passes restic
``--retry-lock`` (``MC_RESTIC_RETRY_LOCK``, default ``30m``, ``0`` turns it
off). The backup, prune and map services run at low
priority (``Nice``, ``CPUWeight``, ``IOWeight``) so the world's start wins
when they overlap.

``minecraftctl world register <world>`` enables the world backup timer
and, on legacy hosts, three map timers. ``world create`` does the same
for a new world by default. Neither enables or starts
``minecraft@<world>``.

Helper Scripts
~~~~~~~~~~~~~~
- **create-world.sh** ``<world> <version> [seed]``: run from ``user_data`` on
  every new instance. Registers the world if it's already on the volume,
  otherwise creates it with ``minecraftctl world create``. Either way it then
  registers every other world on the volume, so all of them keep their backup
  timers. It doesn't start anything.
- **minecraft-active.sh**, **minecraft-world-watch.sh**: the boot unit's and
  the tag watcher's scripts (see "Which world runs"). Installed in
  ``/usr/local/libexec``, not on the ``PATH``, since only their units run
  them.
- **stop-gate** ``--unit UNIT [--min-uptime SECS] -- CMD...``
  (source ``minecraft-stop-gate.sh``): wraps ``minecraft@`` ``ExecStopPost``
  commands. Runs CMD after a clean stop, or after a failure if the main
  process ran at least SECS; otherwise logs and skips it, so a crash loop
  doesn't back up on every iteration. Installed as
  ``/usr/local/libexec/minecraft/stop-gate``, not on the ``PATH``, since only
  the drop-ins run it.
- **stop** ``WORLD MAINPID`` (source ``minecraft-stop.sh``): the
  ``minecraft@`` ``ExecStop``. Writes ``say``, ``save-all`` and ``stop`` to
  the world's stdin FIFO, or sends them over RCON if the FIFO is unavailable,
  then waits for java to exit, so a clean stop exits 0. A stop sent while the
  world is still starting is lost (java runs console commands only after
  "Done"), so it writes ``stop`` again every 10s while java runs, at most 6
  times; unread repeats are discarded with the socket. If neither works, it
  leaves the stop to systemd's SIGTERM (the JVM still saves; exit 143).
  It does nothing when java has already exited (a crash, or ``stop`` typed
  at the console): systemd runs ``ExecStop`` then too, and a ``stop`` left in
  the FIFO would shut down the server ``Restart=`` brings back.
  Installed as ``/usr/local/libexec/minecraft/stop``.
- **backup-maps.sh**: uploads a world's maps to the S3 map bucket.
- **autoshutdown.sh**: the idle check behind ``autoshutdown.timer``.
- **mount-ebs.sh**, **setup-env.sh**, **setup-maps.sh**,
  **configure-caddy.sh**, **publish-dns.sh**: ``user_data`` and boot helpers.

Usage
-----
- Export ``ARTIFACTS_BUCKET`` with your private S3 artifact bucket name.
  The base AMI needs a presigned URL for the pinned unmined-cli build (version/hash come from
  ``unmined.auto.pkrvars.hcl``, kept current by the
  ``unmined-update`` GitHub Actions workflow — see
  ``docs/github-actions.md``). The build instance has no AWS credentials of
  its own, so this has to be generated on the machine invoking ``packer``::

    cd packer
    AWS_PROFILE=minecraft ../scripts/unmined-artifact.sh presign \
      "$(grep -oP '(?<=version = ")[^"]+' unmined.auto.pkrvars.hcl)" \
      "$(grep -oP '(?<=sha256\s{2}= ")[a-f0-9]{64}' unmined.auto.pkrvars.hcl)"

- Build the AMI with::

    cd packer
    AWS_PROFILE=minecraft packer build \
      -var-file=minecraft_jars.auto.pkrvars.hcl \
      -var-file=unmined.auto.pkrvars.hcl \
      -var "unmined_cli_url=<presigned URL from above>" \
      base.pkr.hcl
    AWS_PROFILE=minecraft packer build -var-file=minecraft_jars.auto.pkrvars.hcl minecraft.pkr.hcl

  ``-var-file=unmined.auto.pkrvars.hcl`` has to be passed explicitly:
  packer only auto-loads sibling ``*.auto.pkrvars.hcl`` files when invoked
  against a directory, not when invoked against one specific ``.pkr.hcl``
  file, which is how every ``packer build``/``packer validate`` call in
  this repo works.

- Launch with Terraform (see ``infra/``). ``user_data`` mounts the volume and
  runs ``create-world.sh``.
- Manage worlds on the instance with ``minecraftctl`` (``world list``,
  ``world create``, ``world start``, ...).
- When local serving is enabled, Caddy serves maps from ``/var/www/map`` on the server's domain.
- unmined-cli's own help output (per module/verb, plus its README) is
  mirrored at ``docs/unmined-cli/``, refreshed whenever the pin changes.


Null Builder
------------

Run provisioners on an existing instance over SSH::

    packer build \
      -var "test_host=testmc.minecraft.example.com" \
      -var "test_private_key=~/.ssh/minecraft-packer.pem" \
      ssh.pkr.hcl

Every install provisioner in ``ssh.pkr.hcl`` is commented out, so as checked
in it only copies ``scripts/`` to ``/tmp/scripts`` and reloads systemd.
Uncomment the ones you want to rerun.

docker Builder
--------------

Shares ``scripts/base/install_base_deps.sh`` with the base AMI, so it needs
the same presigned unmined-cli URL (see Usage above)::

    cd packer
    AWS_PROFILE=minecraft packer build \
      -var-file=unmined.auto.pkrvars.hcl \
      -var "unmined_cli_url=<presigned URL, same as above>" \
      docker.pkr.hcl
    docker run -it minecraft-local bash
