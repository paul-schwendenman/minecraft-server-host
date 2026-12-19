# Isolated test deployment. The live server continues to own maps/.
module "map_builder" {
  source          = "../modules/map_builder"
  name            = "minecraft-test-map-builder"
  vpc_id          = module.networking.vpc_id
  subnet_id       = module.networking.public_subnet_id
  backup_bucket   = module.s3_buckets.backup_bucket_name
  map_bucket      = module.s3_buckets.map_bucket_name
  restic_password = var.restic_password
  image_tag       = "manual-v2"
}

output "map_builder" {
  value = module.map_builder.manual
}
