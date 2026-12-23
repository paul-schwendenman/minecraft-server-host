resource "aws_iam_role" "minecraft_ec2" {
  name = "${var.name}-ec2-role"
  assume_role_policy = jsonencode({
    Version = "2012-10-17",
    Statement = [
      {
        Effect    = "Allow",
        Principal = { Service = "ec2.amazonaws.com" },
        Action    = "sts:AssumeRole"
      }
    ]
  })
}

resource "aws_iam_role_policy" "minecraft_ec2_policy" {
  name = "${var.name}-map-backup-policy"
  role = aws_iam_role.minecraft_ec2.id

  policy = jsonencode({
    Version = "2012-10-17",
    Statement = [
      {
        Sid    = "MapUpload",
        Effect = "Allow",
        Action = ["s3:PutObject", "s3:DeleteObject", "s3:ListBucket"],
        Resource = [
          "arn:aws:s3:::${var.map_bucket}",
          "arn:aws:s3:::${var.map_bucket}/*"
        ]
      },
      {
        Sid      = "ReadMapIndex",
        Effect   = "Allow",
        Action   = ["s3:GetObject"],
        Resource = "arn:aws:s3:::${var.map_bucket}/maps/world_manifest.json"
      },
      {
        Sid    = "Backups",
        Effect = "Allow",
        Action = ["s3:PutObject", "s3:GetObject", "s3:DeleteObject", "s3:ListBucket"],
        Resource = [
          "arn:aws:s3:::${var.backup_bucket}",
          "arn:aws:s3:::${var.backup_bucket}/*"
        ]
      }
    ]
  })
}

resource "aws_iam_role_policy" "route53_dns" {
  count = var.route53_zone_id != "" ? 1 : 0
  name  = "${var.name}-route53-dns-policy"
  role  = aws_iam_role.minecraft_ec2.id

  policy = jsonencode({
    Version = "2012-10-17",
    Statement = [
      {
        Sid    = "UpdateDNSRecords",
        Effect = "Allow",
        Action = [
          "route53:ChangeResourceRecordSets"
        ],
        Resource = "arn:aws:route53:::hostedzone/${var.route53_zone_id}",
        Condition = {
          "ForAllValues:StringEquals" = {
            "route53:ChangeResourceRecordSetsRecordTypes" = ["A", "AAAA", "SSHFP"]
          }
        }
      }
    ]
  })
}

# Lets the agent preinstalled on the Ubuntu AMI (amazon-ssm-agent snap) register
# with SSM, for Run Command / Session Manager access without an SSH key.
# Session Manager shells run as ssm-user, not under sshd, so autoshutdown's SSH
# check doesn't see them and the instance can power off mid-session.
resource "aws_iam_role_policy_attachment" "ssm" {
  role       = aws_iam_role.minecraft_ec2.name
  policy_arn = "arn:aws:iam::aws:policy/AmazonSSMManagedInstanceCore"
}

resource "aws_iam_instance_profile" "minecraft_profile" {
  name = "${var.name}-instance-profile"
  role = aws_iam_role.minecraft_ec2.name
}
