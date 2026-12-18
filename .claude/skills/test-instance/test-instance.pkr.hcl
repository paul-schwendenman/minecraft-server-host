# Provision the running test instance with this checkout's scripts and a
# minecraftctl built from it, without baking an AMI. Used by the test-instance
# skill; see docs/test-instance.md. Run from packer/ (asdf picks packer's
# version there):
#
#   packer build \
#     -var "repo=$(git rev-parse --show-toplevel)" \
#     -var "minecraftctl=/path/to/minecraftctl-linux-amd64" \
#     -var 'install_scripts=["minecraft/install_minecraft_service.sh"]' \
#     -var 'after=["sudo systemd-tmpfiles --create"]' \
#     ../.claude/skills/test-instance/test-instance.pkr.hcl

packer {}

variable "host" {
  description = "Test server host name"
  type        = string
  default     = "test.minecraft.paulandsierra.com"
}

variable "private_key" {
  description = "SSH key for the ubuntu user"
  type        = string
  default     = "~/.ssh/minecraft-packer.pem"
}

variable "repo" {
  description = "Absolute path of the checkout under test"
  type        = string
}

variable "minecraftctl" {
  description = "Absolute path of a linux/amd64 minecraftctl built from the checkout"
  type        = string
}

variable "install_scripts" {
  description = "Install scripts to run, relative to packer/scripts/ (they read from /tmp/scripts)"
  type        = list(string)
  default     = []
}

variable "after" {
  description = "Commands to run after the install scripts (tmpfiles, restarts, ...)"
  type        = list(string)
  default     = []
}

source "null" "test" {
  communicator         = "ssh"
  ssh_host             = var.host
  ssh_username         = "ubuntu"
  ssh_private_key_file = var.private_key
}

build {
  name    = "test-instance"
  sources = ["source.null.test"]

  provisioner "shell" {
    inline = ["rm -rf /tmp/scripts && mkdir -p /tmp/scripts"]
  }

  provisioner "file" {
    source      = "${var.repo}/packer/scripts/"
    destination = "/tmp/scripts/"
  }

  provisioner "file" {
    source      = var.minecraftctl
    destination = "/tmp/minecraftctl"
  }

  provisioner "shell" {
    inline = concat(
      [
        "set -e",
        "sudo install -m 755 /tmp/minecraftctl /usr/local/bin/minecraftctl",
        "minecraftctl --version",
      ],
      [for s in var.install_scripts : "bash /tmp/scripts/${s}"],
      ["sudo systemctl daemon-reload"],
      var.after,
      ["sudo rm -rf /tmp/scripts /tmp/minecraftctl"],
    )
  }
}
