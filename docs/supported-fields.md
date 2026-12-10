# Supported fields

The generated pages under `docs/resources/` and `docs/data-sources/` list every attribute of every
resource and data source. This page answers what they cannot: which attribute can be changed on a
live resource, which one destroys and recreates it, and how each resource is imported.

The provider registers resources and data sources, in the following areas:

| Area | Resources | Data sources |
| --- | --- | --- |
| Infrastructure | `asc_vpc`, `asc_subnet`, `asc_vnic`, `asc_virtual_machine`, `asc_volume`, `asc_volume_attachment` | `asc_skus`, `asc_vpc`, `asc_subnet`, `asc_virtual_machine`, `asc_volume` |
| Roles and groups | `asc_role`, `asc_group` | `asc_role`, `asc_group` |
| IP addresses | `asc_ip` | `asc_ips` |
| Backup | `asc_backup_policy` | `asc_backup_policy` |

There is no `asc_load_balancer`, no `asc_group_member` and no `asc_group_role`. Data sources are
read-only throughout, so none of them appears in the change tables below.

## Change behaviour

"In place" means Terraform applies the change to the live resource. "Replaces" means the plan
destroys and recreates it.

### asc_vpc

| Attribute | Schema | Change | Why |
| --- | --- | --- | --- |
| `name` | Required | Replaces | Renaming requires a new VPC. |
| `cidr` | Required | Replaces | Every inline subnet must lie within it. |
| `subnets` | Required, at least one | Replaces when a configured field of an inline subnet changes | Inline subnets cannot be changed in place. Only `name`, `cidr` and `tags` of each element are compared; the computed nested fields are ignored so that an unrelated edit does not replace the VPC. |
| `tags` | Optional | In place | Tags can be changed without replacing the VPC. |

Read-only: `id`, `urn`, `status`, `last_error`, and the `id`, `urn`, `vpc_id`, `status` and
`last_error` of every element of `subnets`.

### asc_subnet

| Attribute | Schema | Change | Why |
| --- | --- | --- | --- |
| `name` | Required | Replaces | |
| `vpc_name` | Required | Replaces | A subnet is addressed by the VPC and subnet name pair. |
| `vpc_id` | Required, UUID v4 | Replaces | |
| `cidr` | Required | Replaces | |
| `tags` | Optional | In place | Tags can be changed without replacing the subnet. |

Read-only: `id`, `urn`, `status`, `last_error`.

### asc_vnic

| Attribute | Schema | Change | Why |
| --- | --- | --- | --- |
| `subnet_urn` | Required | Replaces | A VNIC takes its private IP from its subnet. |
| `name` | Optional, Computed, 1-50 characters | In place | ASC chooses a name when it is omitted, and keeps it while the configuration omits it. |
| `tags` | Optional | In place | Tags can be changed without replacing the VNIC. |

Read-only: `id`, `urn`, `vm_urn`, `private_ip`, `public_ip`, `mac`, `status`, `last_error`.

Create waits until the VNIC leaves `pending`, so `private_ip` is known when a machine is created
with it. ASC refuses to delete a VNIC that is attached to a machine; the provider retries the
deletion for up to the lifecycle timeout, which covers a machine destroyed in the same apply.

### asc_virtual_machine

| Attribute | Schema | Change | Why |
| --- | --- | --- | --- |
| `name` | Required, 1-50 characters, lowercase letter first, then lowercase letters, digits or hyphens, alphanumeric last | Replaces | |
| `sku_id` | Required | Replaces | Changing a machine's SKU in place is not supported by this provider. |
| `vnics` | Required, at least one VNIC URN, no duplicates | Replaces | ASC attaches VNICs it creates the machine or through a VM PUT request. |
| `image` | Optional, Computed | Replaces | Omitted, it requests `ubuntu-24.04-lts`. Keeps its prior value when the configuration omits it, so an unrelated change does not look like a new image. |
| `customization` | Optional, sensitive | Replaces | Write-only; see [what import cannot recover](#what-import-cannot-recover). |
| `tags` | Optional | In place | Tags can be changed without replacing the machine. |

Read-only: `urn`, `vpc_id`, `sku`, `os`, `status`, `last_error`, `attached_volumes`.

### asc_volume

| Attribute | Schema | Change | Why |
| --- | --- | --- | --- |
| `name` | Required, 1-50 characters | Replaces | |
| `size_gib` | Required | In place, growth only | Integer capacity in GiB, from 1 to 3000. A smaller value is rejected at plan time; shrinking requires replacing the volume. |
| `tags` | Optional | In place | Tags can be changed without replacing the volume. |

Read-only: `size_bytes`, `urn`, `status`, `last_error`, `attached_to_vm`, `labels`,
`annotations`.

A plan that changes anything on a volume marks `size_bytes`, `status`, `last_error`,
`attached_to_vm`, `labels` and `annotations` unknown, because both the resize and the tag patch
settle asynchronously and state is taken from an authoritative re-read afterwards.

### asc_volume_attachment

| Attribute | Schema | Change | Why |
| --- | --- | --- | --- |
| `volume_name` | Required | Replaces | |
| `vm_name` | Required | Replaces | Moving a volume is a detach followed by an attach, not an update. |

Read-only: `status`, `last_error`.

An attachment is identified by its volume and virtual machine names. Its status and last error
reflect the volume attachment state. A volume that is gone, or that is now attached to another machine, removes the
resource from state so the next plan recreates it.

### asc_role

| Attribute | Schema | Change | Why |
| --- | --- | --- | --- |
| `name` | Required, 1-50 characters | Replaces | The name identifies the role. Renaming requires a new role. |
| `actions` | Required, set of 1 to 50 strings | In place | The granted actions can be changed without replacing the role. |

Read-only: `urn`.

The role is identified by its name within the configured tenant. Its granted actions form an
unordered set. Role IDs and descriptions are not exposed by this provider.

### asc_group

| Attribute | Schema | Change | Why |
| --- | --- | --- | --- |
| `name` | Required, at least 3 characters | Replaces | Renaming requires a new group. |

Read-only: `id`, `urn`, `description`, `members`, and the `name`, `enabled` and `type` of every
element of `members`.

Members are sorted by name. Group descriptions and membership cannot be changed through this
provider; configuring either read-only field is rejected at plan time.

### asc_ip

ASC assigns an available IP address when this resource is created. There are no configurable
attributes; both attributes are read-only.

| Attribute | Schema | Change | Why |
| --- | --- | --- | --- |
| `ip` | Computed | Forces recreation if lost | The assigned IP address. Kept from state once known, because nothing about it can be recomputed from configuration. |
| `reserved_at` | Computed | Kept from state | Timestamp when the address was reserved. |

Read and import look up the reserved IP address. If it is no longer reserved, the resource is
removed from state and the next plan reserves a new address. A specific address cannot be requested.
Deleting the resource releases the address.

### asc_backup_policy

A backup policy selects resources with a rule and sends their backups to a vault. Every
configurable attribute changes in place; a change is one PATCH that holds only the fields that
changed. The policy is never replaced.

| Attribute | Schema | Change | Why |
| --- | --- | --- | --- |
| `name` | Required, 1-253 characters | In place | Unique among the tenant's policies; a taken name is refused with a conflict. |
| `display_name`, `owner_subject` | Optional, at most 253 characters | In place | Removing one from the configuration clears it. An empty value from ASC is null in state. |
| `state` | Optional, Computed, `draft`, `active` or `disabled` | In place, see below | No default. Kept from state when the configuration omits it, so a policy that is not managed here keeps its state. |
| `on_unmatch` | Optional, Computed, `keep` or `delete` | In place | Defaults to `keep`. |
| `rule.operator` | Optional, Computed, `AND` or `OR` | In place | Defaults to `AND`. |
| `rule.conditions` | Required, at least one | In place | Each condition has `field` (`type` or `tag`), `op` (`eq` or `in`), `key` and `values` (at least one, 1-253 characters each). The order of conditions and values is kept as written. |
| `target.vault` | Required | In place | |
| `target.template_ref` | Optional, Computed | In place | Defaults to `DefaultPolicyTemplate`, the only template ASC accepts. |

Read-only: `id`, `urn`, `tenant_id`, `schema_version`, `created_at` (kept from state) and
`updated_at`.

The rule is checked at plan time the way ASC checks it: `eq` takes exactly one value, a `type`
condition takes no `key` and only the values `vm`, `db` and `file`, and a `tag` condition needs a
non-blank `key`.

A new policy is always a draft. Without `state` it stays a draft; with `state = "active"` the
provider creates the draft and then activates it. If the activation fails, the policy stays in
state and is marked for replacement. ASC allows only these state changes: draft to active, active
to disabled and disabled to active. Any other change, such as active to draft, disabled to draft
or draft to disabled (also on create), fails at plan time with the allowed changes and sends no
request; the provider never replaces the policy or steps through another state to get there.

Read removes the policy from state when ASC no longer has it, and the next plan creates it again.
Deleting a policy that is already gone succeeds. Creating a policy whose name is taken fails with
a message that the existing policy can be imported by its id. There is no schedule or retention
setting on a policy.

## Import

All ten resources are importable.

| Resource | Import ID | Example |
| --- | --- | --- |
| `asc_vpc` | `name` | `terraform import asc_vpc.example production` |
| `asc_subnet` | `vpc-name:subnet-name` | `terraform import asc_subnet.example production:web` |
| `asc_vnic` | `id`, the UUID that ends the URN | `terraform import asc_vnic.example e6981388-97c7-4279-ab96-b270dd70b7df` |
| `asc_virtual_machine` | `name` | `terraform import asc_virtual_machine.example web-01` |
| `asc_volume` | `name` | `terraform import asc_volume.example data-01` |
| `asc_volume_attachment` | `volume-name:vm-name` | `terraform import asc_volume_attachment.example data-01:web-01` |
| `asc_role` | `name` | `terraform import asc_role.example network-admin` |
| `asc_group` | `name` | `terraform import asc_group.example platform-team` |
| `asc_ip` | `ip` | `terraform import asc_ip.example 10.0.0.1` |
| `asc_backup_policy` | `id`, the policy UUID; any other value is rejected before a request is sent | `terraform import asc_backup_policy.example 3f2b8c1e-5d4a-4e7b-9a6c-1d2e3f4a5b6c` |

The two pair-formed identifiers split on the first `:`; an identifier with no separator, or with
nothing on either side of it, is rejected with a diagnostic naming the expected form.

### What import cannot recover

These values cannot be recovered from existing resources. They stay null after an import until
the configuration supplies them.

| Resource | Attributes | Consequence |
| --- | --- | --- |
| `asc_virtual_machine` | `customization` | Write-only. The value in state is the configured one, preserved across reads because it cannot be read back; an import leaves it null. |

## Read behavior and limitations

- `asc_virtual_machine.vnics` is read from the machine in attach order. A create waits until
  every VNIC is attached, so the order is final when it reaches state. A machine that reports no
  VNICs keeps the list in state.
- Attached volume lists and the SKU catalog are sorted to keep their order stable across refreshes.
- Volume capacity is an integer in GiB. `size_bytes` reports the capacity multiplied by 1073741824.
- Provisioning and deletion can take time. The provider waits for completion or reports a timeout
  or resource error.
- Authentication failures, invalid role or group collections and server failures are reported as errors.
  They do not establish that a resource has been deleted. A valid empty role or group collection
  does establish absence, allowing Terraform to recreate a resource deleted outside Terraform.
- Detach a volume before deleting it. The provider reports a refused deletion rather than
  detaching it automatically.
- `asc_volume.attached_to_vm` reports the virtual machine's UUID, while
  `asc_volume_attachment.vm_name` takes its name.
- Load balancers, group membership changes and role assignments are not supported.

## Role and group data sources

Both data sources take a `name` within the configured tenant and are read-only. `asc_role` reports
`urn` and `actions`; `asc_group` reports `id`, `urn`, `description` and `members`.

## IP address data source

`asc_ips` lists the tenant's reserved IP addresses in a stable order. `asc_ip` manages one reserved
address. Neither supports choosing a particular address at creation time.

## Backup policy data source

`asc_backup_policy` finds one policy by `name` and reports every attribute of the resource. It
fails when no policy has that name.
