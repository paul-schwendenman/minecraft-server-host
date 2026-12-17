#!/usr/bin/env bash
set -euxo pipefail

# --- Update system packages (base AMI might be old) ---
sudo apt-get update -qq
sudo DEBIAN_FRONTEND=noninteractive apt-get upgrade -y -qq

# --- Base OS packages ---
sudo add-apt-repository -y universe
sudo apt-get update -qq
sudo apt-get install -y -qq \
  openjdk-25-jre-headless \
  screen unzip wget curl ca-certificates \
  git build-essential jq xfsprogs \
  libicu78

# --- AWS CLI v2 ---
if ! command -v aws >/dev/null 2>&1; then
  echo "[*] Installing AWS CLI v2 with GPG verification"

  # /tmp is RAM-backed tmpfs on 26.04 (~half of RAM on t3.micro): too small
  # for the unpacked CLI, so unpack on disk instead.
  TMPDIR=$(mktemp -d -p /var/tmp)
  cd "$TMPDIR"

  # Fetch the CLI package and signature
  curl -s -O https://awscli.amazonaws.com/awscli-exe-linux-x86_64.zip
  curl -s -O https://awscli.amazonaws.com/awscli-exe-linux-x86_64.zip.sig
  gpg --import /tmp/scripts/base/deps/awscliv2.pub

  # Verify the signature
  echo "[*] Verifying AWS CLI package signature..."
  gpg --verify awscli-exe-linux-x86_64.zip.sig awscli-exe-linux-x86_64.zip

  # Install only if verification passes
  unzip -q awscli-exe-linux-x86_64.zip -d .
  sudo ./aws/install

  cd /
  rm -rf "$TMPDIR"
fi

# --- yq (Go binary, verified checksum) ---
if ! command -v yq >/dev/null 2>&1; then
  echo "[*] Installing yq (Go binary, verified checksum)"
  YQ_VERSION="v4.48.1"
  cd /tmp
  wget -q "https://github.com/mikefarah/yq/releases/download/${YQ_VERSION}/yq_linux_amd64" -O yq_linux_amd64
  echo "99df6047f5b577a9d25f969f7c3823ada3488de2e2115b30a0abb10d9324fd9f  yq_linux_amd64" | sha256sum -c -

  sudo mv yq_linux_amd64 /usr/local/bin/yq
  sudo chmod 0755 /usr/local/bin/yq
  sudo chown root:root /usr/local/bin/yq
fi

# --- Install restic (verified checksum) ---
if ! command -v restic >/dev/null 2>&1; then
  echo "[*] Installing restic"
  RESTIC_VERSION="0.18.1"
  cd /tmp
  wget -q "https://github.com/restic/restic/releases/download/v${RESTIC_VERSION}/restic_${RESTIC_VERSION}_linux_amd64.bz2" -O restic.bz2
  echo "680838f19d67151adba227e1570cdd8af12c19cf1735783ed1ba928bc41f363d  restic.bz2" | sha256sum -c -
  bunzip2 restic.bz2
  sudo mv restic /usr/local/bin/restic
  sudo chmod 0755 /usr/local/bin/restic
  sudo chown root:root /usr/local/bin/restic
fi

# --- Install uNmINeD CLI ---
UNMINED_DIR="/opt/unmined"
MAP_DIR="/var/www/map"

# UNMINED_URL/UNMINED_SHA256 come from packer/unmined.auto.pkrvars.hcl via
# base.pkr.hcl, which passes a presigned URL into the S3 artifacts mirror
# (unmined.net only serves a rolling "-dev" build with no stable download
# URL, so the mirror is what makes this reproducible). See
# docs/plans/unmined-cli-docs-plan.md.
: "${UNMINED_URL:?UNMINED_URL not set (see packer/base.pkr.hcl)}"
: "${UNMINED_SHA256:?UNMINED_SHA256 not set (see packer/unmined.auto.pkrvars.hcl)}"

if [[ ! -x "${UNMINED_DIR}/unmined-cli" ]]; then
  sudo rm -rf "${UNMINED_DIR}"
  sudo mkdir -p "${UNMINED_DIR}"

  # On disk, not /tmp (tmpfs): see the AWS CLI note above.
  TMPDIR=$(mktemp -d -p /var/tmp)
  wget -q -O "${TMPDIR}/unmined-cli.tgz" "${UNMINED_URL}"
  echo "${UNMINED_SHA256}  ${TMPDIR}/unmined-cli.tgz" | sha256sum -c -
  tar -xzf "${TMPDIR}/unmined-cli.tgz" -C "${TMPDIR}"

  EXTRACTED_DIR=$(find "${TMPDIR}" -maxdepth 1 -type d -name "unmined-cli_*_linux-x64" | head -n1)
  sudo mv "${EXTRACTED_DIR}"/* "${UNMINED_DIR}/"
  sudo chmod +x "${UNMINED_DIR}/unmined-cli"
  rm -rf "${TMPDIR}"
fi

# --- Install Caddy (official repo) ---
if ! command -v caddy >/dev/null 2>&1; then
  sudo apt-get install -y -qq debian-keyring debian-archive-keyring apt-transport-https
  curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/gpg.key' \
    | sudo gpg --dearmor -o /usr/share/keyrings/caddy-stable-archive-keyring.gpg
  curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt' \
    | sudo tee /etc/apt/sources.list.d/caddy-stable.list >/dev/null
  sudo chmod o+r /usr/share/keyrings/caddy-stable-archive-keyring.gpg
  sudo chmod o+r /etc/apt/sources.list.d/caddy-stable.list
  sudo apt-get update -qq
  sudo apt-get install -y -qq caddy
fi

# --- Configure Caddy + map directory ---
sudo mkdir -p "${MAP_DIR}"
sudo chmod -R 775 "${MAP_DIR}"

sudo tee /etc/caddy/Caddyfile >/dev/null <<EOF
:80 {
    root * ${MAP_DIR}
    file_server
}
EOF

sudo systemctl enable caddy
sudo systemctl restart caddy

