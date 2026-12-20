# Minecraft Server Host

[![Web app checks](https://github.com/paul-schwendenman/minecraft-server-host/actions/workflows/web-apps.yml/badge.svg)](https://github.com/paul-schwendenman/minecraft-server-host/actions/workflows/web-apps.yml) [![MIT License](https://img.shields.io/badge/license-MIT-blue)](license) ![Minecraft Java Edition](https://img.shields.io/badge/Minecraft-Java_Edition-41752b)

**Let your friends start game night without waiting for you.**

Host Minecraft Java Edition in your own AWS account. Your group can pick a world and start the server from a browser, then join from Minecraft. After everyone logs off, the server shuts itself down to save on EC2 compute.

![Server controls showing a running sample world, two players online, and Stop and Refresh buttons](docs/controls.png)

```mermaid
flowchart LR
    A["Pick a world"] --> B["Start in browser"]
    B --> C["Join in Minecraft"]
    C --> D["Last player leaves"]
    D --> E["Idle checks stop EC2"]
```

[Estimate costs](#what-does-it-cost) · [Explore the architecture](#architecture) · [Set up a host](#set-up-a-host) · [Run the web app locally](#run-the-web-app-locally)

## Choose a world

**Keep several worlds on one host.** Switch between a long-running survival world and a fresh start. Each world can have its own Minecraft version and [map settings](docs/map-build-config.rst).

![The sample world with the server off, a Play button, and map previews for the Overworld, Nether, and End](docs/worlds.png)

## Between game nights

**Plan the next build.** Publish maps to S3 so your group can browse them even while the game server is off. Scout a route, find a building site, or revisit an old world. The maps are snapshots, so new builds appear after the next map export.

![Overworld map viewer showing a village by the water](docs/map-viewer.png)

*The viewer here uses a static sample. A deployed server loads the interactive uNmINeD export.*

**Spend less time running an empty server.** A timer checks every five minutes. With a world running, two consecutive empty checks normally stop the instance about five to ten minutes after the last player leaves. If you render maps at shutdown, EC2 stays on until the job finishes and the next idle check runs. Storage and other AWS charges can continue while EC2 is stopped.

## What does it cost?

At 40 hours of runtime per month, the example host costs **$4.23 for compute, public IPv4 and storage**, compared with $22.03 for 730 hours. DNS, backups, traffic and other services are extra. [See the rates and assumptions](docs/hosting.md#what-does-a-month-cost).

## Architecture

The browser and the Minecraft client take separate paths. The web app sends control requests through CloudFront and API Gateway. Gameplay connects directly to EC2.

```mermaid
flowchart TD
    Browser --> CF[CloudFront]
    CF -->|Web app and maps| S3[(S3)]
    CF -->|API requests| API[API Gateway]
    API --> Control[Control Lambda]
    API --> Details[Details Lambda]
    API --> Worlds[Worlds Lambda]
    Worlds -->|Read map manifest| S3
    Control -->|Manage instance| EC2[Minecraft on EC2]
    Details -->|Ping server| EC2
    Client[Minecraft client] -->|Play| EC2
    EC2 -->|Back up worlds| Backups[(S3 backups)]
    EC2 -.->|Publish local maps| S3
```

On the host, systemd runs Minecraft and schedules idle checks. [minecraftctl](minecraftctl/README.md) manages worlds, sends RCON commands, and builds static maps with uNmINeD.

### Choose how to build maps

Maps are optional. The same server image supports all three [Terraform map modes](infra/README.md#map-builds-on-the-game-host). Dashed arrows show optional paths.

```mermaid
flowchart TD
    Idle["Idle checks stop Minecraft"] --> Backup["Save world and run backup hook"]
    Backup -.->|shutdown| Local["Render on the game host"]
    Local -.->|Serve while the host is on| Caddy["Caddy"]
    Local -.->|Upload| Maps[("S3 live maps")]
    Backup -.->|offbox| Stop["EC2 stops"]
    Stop --> Events["EventBridge"] --> Workflow["Step Functions"]
    Workflow --> Task["Fargate Spot restores the backup and renders"]
    Task --> Trial[("S3 isolated test output")]
```

- **`shutdown`** renders after Minecraft stops during managed idle shutdown. You can keep the files locally, serve them with Caddy, upload them to S3, or do both. A direct EC2 stop bypasses this job.
- **`offbox`** leaves rendering to a separate builder. The [Fargate example](map-builder/README.md#automatic-trial) writes to an isolated test prefix. Selecting this mode alone stops updates to the maps in the web app.
- **`disabled`** skips automatic map work on the host. World backups continue. Leave any separate builder trigger disabled too.

Omit `map_build_mode` to retain the original timer-based builds and uploads. The [hosting guide](docs/hosting.md#prepare-the-optional-map-trial) explains how to try the separate builder alongside them.

> **Operator tip** If RCON fails to report the player count, the idle check treats the server as empty. If the server stops during play, check `journalctl -t autoshutdown` for timeouts or authentication errors.

## Set up a host

Follow the [AWS deployment guide](docs/hosting.md) to customize the test stack, build the server image, deploy the apps and verify your first session. To try the controls without AWS, [run the local demo](#run-the-web-app-locally).

> [!WARNING]
> The example control API has no authentication. Anyone who can reach it can request a start or stop. [Review access before deploying](docs/hosting.md#decide-who-can-play-and-who-can-run-the-server).

## Run the web app locally

With Node.js and pnpm installed, start the Worlds development server from the repository root.

```sh
cd minecraft-ui
pnpm install --frozen-lockfile
pnpm build:data
pnpm build:ui
pnpm dev:worlds
```

Open [the sample world](http://localhost:5173/worlds/default) to explore the dimension previews. The development server simulates the API, so you can try the controls without starting an EC2 instance.

To build the three Lambda packages locally, run `make lambdas` from the repository root with `uv` installed.

## FAQ

**Does stopping the server erase my world?** No. The test stack stores worlds on a separate EBS volume that stays attached when EC2 stops. Keep independent backups in case of data loss.

**Can we switch worlds mid-session?** Have everyone disconnect first. The app disables switching while players are online.

**When can I join after pressing Start?** Wait for Controls to show the Minecraft version and player count. EC2 can be running while Minecraft is still loading the world.

## Operations

- [Work with a test instance](docs/test-instance.md)
- [Move a world between servers](docs/moving-worlds.md)
- [Rotate the restic backup password](docs/rotate-restic-password.md)

[MIT License](license)
