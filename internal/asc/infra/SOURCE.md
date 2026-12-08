# infra-gateway OpenAPI source

`openapi.json` is a verbatim copy of the Terraform-facing spec that ASC builds. Do not
edit it by hand; regenerate it in ASC and copy it here.

- ASC target: `//clients/infra-gateway:openapi3_terraform` (`bazel-bin/clients/infra-gateway/openapi3.terraform.json`)
- ASC revision: `094caf1e6e7b1927c3e995dec6ef3c5d06fac47b` (local storage-contract branch).
- sha256: `d57706149c479225acfbc30f14451a564efb06eba48b01658b8272f7795324fc`

It includes the required `bootDisk` object on `CreateVMRequest` (ASC commit `12e151d01`), the
required VPC `cidr` and the removal of subnet `type` (ASC PRs #1193 and #1194), and the removal
of `enableLogging` from virtual machines. Virtual machines are created with `vnics`, a list of
VNIC URNs, instead of `vpcID`, and report them in `vnics` on `GET /vms/{vmName}`. The
`CreateVNIC`, `GetVNIC`, `PatchVNIC` (tags), `UpdateVNIC` (name and public IP) and `DeleteVNIC`
operations manage the interfaces.

The allowlist in ASC's `clients/infra-gateway/terraform-operations.json` decides which operations
the spec holds. After copying a new spec, update the revision and sha256 above and run
`make generate`; `make check-generated` verifies the local checksum and generated code.
To verify provenance, rebuild the ASC target at the recorded commit and compare its sha256.

The storage contract uses integer `size_gib` (1–3000), removes storage class,
access mode, create-time tags and volume mode, and reports OS identity as a URN.
