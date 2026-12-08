# ssm

Joins coherent, fresh `aws_ssm_host_application` and `aws_ssm_host_platform`
inventory into NVD CPE 2.3 `vulnerability.affected_product` impact evaluation.

## Ownership & Fail-Closed Rules

- Uses `storage/postgres/facts/ssmhost.BuildInventoryIndex` so SSM host tuple
  isolation (`partition`, `account_id`, `region`, `instance_id`), capture
  freshness, platform pairing, conflict detection, and tombstone exclusion are
  preserved identically to the canonical SSM host projection.
- Stale (`!inv.IsFreshCompleteCapture()`), conflicted, or tombstoned streams do
  not produce vulnerable host findings.
- Matched findings carry host anchor identity (`SubjectKind: "ec2_instance"`,
  `SubjectID: instanceID`, `HostInstanceID: instanceID`, `RuntimeReachability:
  "ssm_host"`), deterministic host-scoped `PackageID`, mapped CPE confidence
  (`"cpe_mapped"` from `cpe.Match`),
  and evidence path including `aws_ssm_host_application` (plus
  `aws_ssm_host_platform` when a coherent paired platform observation exists).
