# One-shot tasks. Optional stop-event wiring lives in automatic.tf.
variable "name" {
  type = string
}
variable "vpc_id" {
  type = string
}
variable "subnet_id" {
  type = string
}
variable "backup_bucket" {
  type = string
}
variable "map_bucket" {
  type = string
}
variable "restic_password" {
  type      = string
  sensitive = true
}
variable "image_tag" {
  type = string
}

data "aws_region" "current" {}

locals {
  region = data.aws_region.current.region
  backup = "arn:aws:s3:::${var.backup_bucket}"
  maps   = "arn:aws:s3:::${var.map_bucket}"
  assume = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "ecs-tasks.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}

resource "aws_ecr_repository" "builder" {
  name                 = var.name
  image_tag_mutability = "IMMUTABLE"
}

resource "aws_ecs_cluster" "builder" {
  name = var.name
}

resource "aws_ecs_cluster_capacity_providers" "spot" {
  cluster_name       = aws_ecs_cluster.builder.name
  capacity_providers = ["FARGATE", "FARGATE_SPOT"]
  default_capacity_provider_strategy {
    capacity_provider = "FARGATE_SPOT"
    weight            = 1
  }
}

resource "aws_cloudwatch_log_group" "builder" {
  name              = "/ecs/${var.name}"
  retention_in_days = 14
}

resource "aws_security_group" "builder" {
  name        = var.name
  description = "Outbound HTTPS for one-shot map builds"
  vpc_id      = var.vpc_id
  egress {
    from_port   = 443
    to_port     = 443
    protocol    = "tcp"
    cidr_blocks = ["0.0.0.0/0"]
  }
}

resource "aws_ssm_parameter" "password" {
  name  = "/${var.name}/restic-password"
  type  = "SecureString"
  value = var.restic_password
}

resource "aws_iam_role" "execution" {
  name               = "${var.name}-execution"
  assume_role_policy = local.assume
}

resource "aws_iam_role_policy" "execution" {
  name = "start-builder"
  role = aws_iam_role.execution.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      { Effect = "Allow", Action = "ecr:GetAuthorizationToken", Resource = "*" },
      {
        Effect   = "Allow"
        Action   = ["ecr:BatchCheckLayerAvailability", "ecr:GetDownloadUrlForLayer", "ecr:BatchGetImage"]
        Resource = aws_ecr_repository.builder.arn
      },
      {
        Effect   = "Allow"
        Action   = ["logs:CreateLogStream", "logs:PutLogEvents"]
        Resource = "${aws_cloudwatch_log_group.builder.arn}:*"
      },
      { Effect = "Allow", Action = "ssm:GetParameters", Resource = aws_ssm_parameter.password.arn }
    ]
  })
}

resource "aws_iam_role" "task" {
  name               = "${var.name}-task"
  assume_role_policy = local.assume
}

resource "aws_iam_role_policy" "task" {
  name = "restore-and-publish-test"
  role = aws_iam_role.task.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Effect   = "Allow"
        Action   = ["s3:GetBucketLocation", "s3:ListBucket"]
        Resource = [local.backup, local.maps]
      },
      { Effect = "Allow", Action = "s3:GetObject", Resource = "${local.backup}/*" },
      {
        Effect   = "Allow"
        Action   = ["s3:PutObject", "s3:DeleteObject"]
        Resource = "${local.backup}/locks/*"
      },
      {
        Effect   = "Allow"
        Action   = ["s3:GetObject", "s3:PutObject"]
        Resource = "${local.maps}/map-builder-test/*"
      }
    ]
  })
}

resource "aws_ecs_task_definition" "builder" {
  family                   = var.name
  requires_compatibilities = ["FARGATE"]
  network_mode             = "awsvpc"
  cpu                      = "4096"
  memory                   = "8192"
  execution_role_arn       = aws_iam_role.execution.arn
  task_role_arn            = aws_iam_role.task.arn
  runtime_platform {
    operating_system_family = "LINUX"
    cpu_architecture        = "X86_64"
  }
  container_definitions = jsonencode([{
    name      = "builder"
    image     = "${aws_ecr_repository.builder.repository_url}:${var.image_tag}"
    essential = true
    command   = ["--help"]
    environment = [
      { name = "RESTIC_REPOSITORY", value = "s3:s3.${local.region}.amazonaws.com/${var.backup_bucket}" },
      { name = "AWS_DEFAULT_REGION", value = local.region }
    ]
    secrets = [{ name = "RESTIC_PASSWORD", valueFrom = aws_ssm_parameter.password.arn }]
    logConfiguration = {
      logDriver = "awslogs"
      options = {
        awslogs-group         = aws_cloudwatch_log_group.builder.name
        awslogs-region        = local.region
        awslogs-stream-prefix = "map"
      }
    }
  }])
}

output "manual" {
  value = {
    cluster = aws_ecs_cluster.builder.name
    task    = aws_ecs_task_definition.builder.arn
    image   = "${aws_ecr_repository.builder.repository_url}:${var.image_tag}"
    bucket  = var.map_bucket
    logs    = aws_cloudwatch_log_group.builder.name
    network = {
      awsvpcConfiguration = {
        assignPublicIp = "ENABLED"
        securityGroups = [aws_security_group.builder.id]
        subnets        = [var.subnet_id]
      }
    }
  }
}
