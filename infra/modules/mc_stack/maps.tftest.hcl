mock_provider "aws" {}

variables {
  name                 = "maps-test"
  ami_id               = "ami-00000000000000000"
  availability_zone    = "us-east-2a"
  vpc_id               = "vpc-test"
  subnet_id            = "subnet-test"
  key_name             = "test"
  iam_instance_profile = "test"
  map_bucket           = "test-maps"
  restic_password      = "fixture"
  world_version        = "26.4"
  route53_zone_id      = "example"
  route53_dns_name     = "minecraft.example.com"
}

run "legacy" {
  command = plan
  assert {
    condition     = length(aws_security_group.minecraft.ingress) == 4 && aws_instance.minecraft.user_data_replace_on_change
    error_message = "Returning to legacy must restore web ingress and reprovision the host."
  }
}

run "offbox" {
  command = plan
  variables { map_build_mode = "offbox" }
  assert {
    condition     = length(aws_security_group.minecraft.ingress) == 2 && aws_instance.minecraft.user_data_replace_on_change && strcontains(local.setup_maps, "setup-maps.sh offbox false false")
    error_message = "Off-box must close both web ports and rerun provisioning."
  }
}

run "disabled" {
  command = plan
  variables { map_build_mode = "disabled" }
  assert {
    condition     = length(aws_security_group.minecraft.ingress) == 2
    error_message = "A disabled host must not open web ports."
  }
}

run "upload_only" {
  command = plan
  variables {
    map_build_mode       = "shutdown"
    upload_shutdown_maps = true
  }
  assert {
    condition     = length(aws_security_group.minecraft.ingress) == 2
    error_message = "Uploading maps does not need inbound web ports."
  }
}

run "local_serving" {
  command = plan
  variables {
    map_build_mode   = "shutdown"
    serve_local_maps = true
  }
  assert {
    condition     = length(aws_security_group.minecraft.ingress) == 4 && strcontains(local.setup_maps, "setup-maps.sh shutdown true false")
    error_message = "Serving maps requires both HTTP and HTTPS."
  }
}

run "invalid_serving" {
  command = plan
  variables {
    map_build_mode   = "disabled"
    serve_local_maps = true
  }
  expect_failures = [aws_instance.minecraft]
}

run "invalid_mode" {
  command = plan
  variables { map_build_mode = "invalid" }
  expect_failures = [var.map_build_mode]
}
