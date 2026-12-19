locals {
  # Keep existing stacks unchanged until the new AMI and publisher are ready.
  serve_maps = var.map_build_mode == null || var.serve_local_maps
  setup_maps = var.map_build_mode == null ? "/usr/local/bin/setup-maps.sh" : chomp(<<-SCRIPT
    test -x /usr/local/libexec/minecraft/idle || { echo "AMI lacks map mode support"; exit 1; }
    /usr/local/bin/setup-maps.sh ${var.map_build_mode} ${var.serve_local_maps} ${var.upload_shutdown_maps} || exit 1
  SCRIPT
  )
}

resource "aws_security_group" "minecraft" {
  name        = "${var.name}-sg"
  description = "Allow Minecraft, SSH, and Web"
  vpc_id      = var.vpc_id

  ingress {
    description      = "Minecraft"
    from_port        = 25565
    to_port          = 25565
    protocol         = "tcp"
    cidr_blocks      = ["0.0.0.0/0"]
    ipv6_cidr_blocks = ["::/0"]
  }

  ingress {
    description = "SSH"
    from_port   = 22
    to_port     = 22
    protocol    = "tcp"
    cidr_blocks = var.ssh_cidr_blocks
  }

  dynamic "ingress" {
    for_each = local.serve_maps ? { HTTP = 80, HTTPS = 443 } : {}
    content {
      description      = ingress.key
      from_port        = ingress.value
      to_port          = ingress.value
      protocol         = "tcp"
      cidr_blocks      = ["0.0.0.0/0"]
      ipv6_cidr_blocks = ["::/0"]
    }
  }

  egress {
    from_port        = 0
    to_port          = 0
    protocol         = "-1"
    cidr_blocks      = ["0.0.0.0/0"]
    ipv6_cidr_blocks = ["::/0"]
  }
}

resource "aws_instance" "minecraft" {
  ami                         = var.ami_id
  instance_type               = var.instance_type
  subnet_id                   = var.subnet_id
  vpc_security_group_ids      = [aws_security_group.minecraft.id]
  iam_instance_profile        = var.iam_instance_profile
  key_name                    = var.key_name
  associate_public_ip_address = true
  availability_zone           = var.availability_zone
  ipv6_address_count          = 1

  root_block_device {
    volume_size = var.root_volume_size
    volume_type = "gp3"
  }

  # Expose tags to instance metadata: minecraft-active.service reads the
  # ActiveWorld tag at boot to decide which world to start.
  metadata_options {
    http_endpoint          = "enabled"
    http_tokens            = "required"
    instance_metadata_tags = "enabled"
  }

  # Cloud-init runs once. A mode change must provision a new root volume.
  user_data_replace_on_change = var.map_build_mode != null

  lifecycle {
    precondition {
      condition     = (!var.serve_local_maps && !var.upload_shutdown_maps) || var.map_build_mode == "shutdown"
      error_message = "Local serving and upload require shutdown mode."
    }
    precondition {
      condition     = !var.upload_shutdown_maps || var.map_bucket != ""
      error_message = "Uploading local maps requires a map bucket."
    }
    ignore_changes = [
      associate_public_ip_address,
      # Set by the control lambda (/start?world=), not by Terraform
      tags["ActiveWorld"],
      tags_all["ActiveWorld"],
    ]
  }

  user_data = <<-EOT
              #!/bin/bash
              /usr/local/bin/mount-ebs.sh
              /usr/local/bin/setup-env.sh
              ${local.setup_maps}
              /usr/local/bin/create-world.sh ${var.world_name} ${var.world_version} ${var.world_seed}
              if ! grep -q '^MC_MAP_BUCKET=' /etc/minecraft.env; then
                echo "MC_MAP_BUCKET=${var.map_bucket}" | sudo tee -a /etc/minecraft.env
              else
                echo "MC_MAP_BUCKET already set, skipping append"
              fi
              if ! grep -q '^MC_DEFAULT_WORLD=' /etc/minecraft.env; then
                echo "MC_DEFAULT_WORLD=${var.world_name}" | sudo tee -a /etc/minecraft.env
              else
                echo "MC_DEFAULT_WORLD already set, skipping append"
              fi
              if ! grep -q '^MC_WORLD_BUCKET=' /etc/minecraft.env; then
                echo "MC_WORLD_BUCKET=${var.backup_bucket}" | sudo tee -a /etc/minecraft.env
              else
                echo "MC_WORLD_BUCKET already set, skipping append"
              fi
              if ! grep -q '^RESTIC_PASSWORD=' /etc/minecraft.env; then
                echo "RESTIC_PASSWORD=${var.restic_password}" | sudo tee -a /etc/minecraft.env
              else
                echo "RESTIC_PASSWORD already set, skipping append"
              fi
              %{if var.route53_zone_id != "" && var.route53_dns_name != ""}
              if ! grep -q '^ROUTE53_ZONE_ID=' /etc/minecraft.env; then
                echo "ROUTE53_ZONE_ID=${var.route53_zone_id}" | sudo tee -a /etc/minecraft.env
              fi
              if ! grep -q '^ROUTE53_DNS_NAME=' /etc/minecraft.env; then
                echo "ROUTE53_DNS_NAME=${var.route53_dns_name}" | sudo tee -a /etc/minecraft.env
              fi
              %{if local.serve_maps}/usr/local/bin/configure-caddy.sh ${var.route53_dns_name}%{endif}
              %{endif}
              EOT

  tags = {
    Name = "${var.name}-server"
  }
}

resource "aws_ebs_volume" "world" {
  availability_zone = var.availability_zone
  size              = var.data_volume_size
  type              = "gp3"

  tags = {
    Name = "${var.name}-world-data"
  }
  lifecycle {
    prevent_destroy = true
  }
}

resource "aws_volume_attachment" "world_attachment" {
  device_name = var.data_volume_device_name
  volume_id   = aws_ebs_volume.world.id
  instance_id = aws_instance.minecraft.id
}
