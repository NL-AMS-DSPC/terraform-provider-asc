data "asc_backup_policy" "example" {
  name = "gold-vms"
}

output "example_backup_policy_state" {
  value = data.asc_backup_policy.example.state
}
