# Isolated test deployment. The live server continues to own maps/.
module "map_builder" {
  source          = "../modules/map_builder"
  name            = "minecraft-test-map-builder"
  vpc_id          = module.networking.vpc_id
  subnet_id       = module.networking.public_subnet_id
  backup_bucket   = module.s3_buckets.backup_bucket_name
  map_bucket      = module.s3_buckets.map_bucket_name
  restic_password = var.restic_password
  image_tag       = "automatic-v1"
  automatic = {
    instance_id            = module.mc_stack.instance_id
    worlds                 = ["default"]
    legacy_config_snapshot = "ef4559411351d3f721d66906a112ad27b2f622502ceba332901b9efcaf33766c"
    webp                   = true
    enabled                = true
  }
}

output "map_builder" {
  value = module.map_builder.manual
}
