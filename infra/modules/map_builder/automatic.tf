variable "automatic" {
  description = "Optional isolated test builds triggered by this game server stopping."
  type = object({
    instance_id            = string
    worlds                 = list(string)
    legacy_config_snapshot = optional(string)
    webp                   = optional(bool, false)
    enabled                = optional(bool, false)
  })
  default = null
  validation {
    condition = var.automatic == null ? true : length(var.automatic.worlds) > 0 && alltrue([
      for world in var.automatic.worlds : can(regex("^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$", world))
    ])
    error_message = "Specify at least one world name."
  }
}

data "aws_caller_identity" "current" {}

locals {
  auto      = var.automatic == null ? {} : { test = var.automatic }
  task_arn  = "${replace(aws_ecs_cluster.builder.arn, ":cluster/", ":task/")}/*"
  event_arn = "arn:aws:events:${local.region}:${data.aws_caller_identity.current.account_id}:rule/StepFunctionsGetEventsForECSTaskRule"
}

resource "aws_iam_role_policy" "owner" {
  for_each = local.auto
  name     = "check-builder-owner"
  role     = aws_iam_role.task.id
  policy = jsonencode({
    Version   = "2012-10-17"
    Statement = [{ Effect = "Allow", Action = "ecs:DescribeTasks", Resource = local.task_arn }]
  })
}

resource "aws_iam_role" "workflow" {
  for_each = local.auto
  name     = "${var.name}-workflow"
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow", Action = "sts:AssumeRole", Principal = { Service = "states.amazonaws.com" }
      Condition = { StringEquals = { "aws:SourceAccount" = data.aws_caller_identity.current.account_id } }
    }]
  })
}

resource "aws_iam_role_policy" "workflow" {
  for_each = local.auto
  role     = aws_iam_role.workflow[each.key].id
  name     = "run-builder"
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Effect    = "Allow", Action = "ecs:RunTask", Resource = aws_ecs_task_definition.builder.arn
        Condition = { ArnEquals = { "ecs:cluster" = aws_ecs_cluster.builder.arn } }
      },
      { Effect = "Allow", Action = ["ecs:DescribeTasks", "ecs:StopTask"], Resource = local.task_arn },
      {
        Effect    = "Allow", Action = "iam:PassRole", Resource = [aws_iam_role.task.arn, aws_iam_role.execution.arn]
        Condition = { StringEquals = { "iam:PassedToService" = "ecs-tasks.amazonaws.com" } }
      },
      { Effect = "Allow", Action = ["events:PutTargets", "events:PutRule", "events:DescribeRule"], Resource = local.event_arn }
    ]
  })
}

# Standard executions wait for ECS completion. A successful RunTask response
# alone cannot tell us whether Spot interrupted a render.
resource "aws_sfn_state_machine" "builder" {
  for_each   = local.auto
  name       = var.name
  role_arn   = aws_iam_role.workflow[each.key].arn
  depends_on = [aws_iam_role_policy.workflow, aws_iam_role_policy.owner, aws_ecs_cluster_capacity_providers.spot]
  definition = jsonencode({
    StartAt = "Build"
    States = {
      Build = {
        Type           = "Task"
        Resource       = "arn:aws:states:::ecs:runTask.sync"
        TimeoutSeconds = 14400
        Parameters = {
          Cluster                  = aws_ecs_cluster.builder.arn
          TaskDefinition           = aws_ecs_task_definition.builder.arn
          CapacityProviderStrategy = [{ CapacityProvider = "FARGATE_SPOT", Weight = 1 }]
          NetworkConfiguration = {
            AwsvpcConfiguration = {
              AssignPublicIp = "ENABLED"
              SecurityGroups = [aws_security_group.builder.id]
              Subnets        = [var.subnet_id]
            }
          }
          Overrides = {
            ContainerOverrides = [{
              Name = "builder"
              Command = concat(["--automatic"], each.value.worlds, ["--bucket", var.map_bucket, "--image", var.image_tag],
                each.value.legacy_config_snapshot == null ? [] : ["--legacy", each.value.legacy_config_snapshot],
              each.value.webp ? ["--webp"] : [])
            }]
          }
        }
        Retry = [{ ErrorEquals = ["States.ALL"], IntervalSeconds = 90, BackoffRate = 2, MaxAttempts = 2 }]
        Next  = "CheckExit"
      }
      CheckExit = {
        Type    = "Choice"
        Choices = [{ Variable = "$.Containers[0].ExitCode", NumericEquals = 0, Next = "Done" }]
        Default = "Failed"
      }
      Done   = { Type = "Succeed" }
      Failed = { Type = "Fail", Error = "BuilderFailed" }
    }
  })
}

resource "aws_cloudwatch_event_rule" "stopped" {
  for_each = local.auto
  name     = "${var.name}-stopped"
  state    = each.value.enabled ? "ENABLED" : "DISABLED"
  event_pattern = jsonencode({
    source        = ["aws.ec2"]
    "detail-type" = ["EC2 Instance State-change Notification"]
    detail = {
      "instance-id" = [each.value.instance_id]
      state         = ["stopped"]
    }
  })
}

resource "aws_iam_role" "events" {
  for_each = local.auto
  name     = "${var.name}-events"
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow", Action = "sts:AssumeRole", Principal = { Service = "events.amazonaws.com" }
      Condition = { ArnEquals = { "aws:SourceArn" = aws_cloudwatch_event_rule.stopped[each.key].arn } }
    }]
  })
}

resource "aws_iam_role_policy" "events" {
  for_each = local.auto
  role     = aws_iam_role.events[each.key].id
  name     = "start-builder"
  policy = jsonencode({
    Version   = "2012-10-17"
    Statement = [{ Effect = "Allow", Action = "states:StartExecution", Resource = aws_sfn_state_machine.builder[each.key].arn }]
  })
}

resource "aws_cloudwatch_event_target" "builder" {
  for_each   = local.auto
  rule       = aws_cloudwatch_event_rule.stopped[each.key].name
  target_id  = "map-builder"
  arn        = aws_sfn_state_machine.builder[each.key].arn
  role_arn   = aws_iam_role.events[each.key].arn
  depends_on = [aws_iam_role_policy.events]
}
