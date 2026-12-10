# Backs up every virtual machine tagged AtosBackup=Gold to the vault-ceph vault.
resource "asc_backup_policy" "example" {
  name         = "gold-vms"
  display_name = "Gold virtual machines"

  # Optional: a new policy is a draft; active puts it to work.
  state = "active"

  rule = {
    operator = "AND"
    conditions = [
      { field = "type", op = "in", values = ["vm"] },
      { field = "tag", op = "eq", key = "AtosBackup", values = ["Gold"] },
    ]
  }

  target = {
    vault = "vault-ceph"
  }
}
