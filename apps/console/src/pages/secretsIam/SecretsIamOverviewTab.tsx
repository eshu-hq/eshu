// pages/secretsIam/SecretsIamOverviewTab.tsx
// Tab 1 (Overview) of the Secrets & IAM Posture Workbench:
//   - Clickable summary bucket cards that pivot directly into pre-filtered tabs
//   - S3 External-Principal Grant Posture panel (#5643)

import { SecretsIamTruthBar } from "./SecretsIamShared";
import { formatSecretsLabel, stateBadgeTone, type SecretsIamTab } from "./secretsIamTabState";
import type { EshuTruth } from "../../api/envelope";
import type {
  SecretsIamBucketCount,
  SecretsIamGrantPosture,
  SecretsIamPostureSummary,
} from "../../api/secretsIam";
import { Badge, Panel, StatTile } from "../../components/atoms";
import { fmt } from "../../console/types";

export interface SummaryPivot {
  readonly patch: Readonly<Record<string, string | null>>;
  readonly tab: SecretsIamTab;
}

export default function SecretsIamOverviewTab({
  onPivot,
  summary,
  truth,
}: {
  readonly onPivot: (pivot: SummaryPivot) => void;
  readonly summary: SecretsIamPostureSummary;
  readonly truth: EshuTruth | null;
}): React.JSX.Element {
  const grants = summary.s3ExternalPrincipalGrantPosture;
  return (
    <div className="secrets-iam-overview" data-testid="secrets-iam-overview-tab">
      <Panel
        sub="Grouped counts for one reducer scope — click any bucket to filter its detail tab"
        title="Posture summary"
      >
        <SecretsIamTruthBar truth={truth} />
        <div className="secrets-iam-summary">
          <BucketCard
            buckets={summary.identityTrustChainsByState}
            onSelect={(bucket) =>
              onPivot({
                tab: "chains",
                patch: {
                  state: bucket,
                  chain_id: null,
                  workload_object_id: null,
                  service_account_join_key: null,
                  iam_role_fingerprint: null,
                },
              })
            }
            title="Trust chains by state"
          />
          <BucketCard
            buckets={summary.secretAccessPathsByState}
            onSelect={(bucket) =>
              onPivot({
                tab: "paths",
                patch: {
                  state: bucket,
                  path_id: null,
                  chain_id: null,
                  vault_mount_join_key: null,
                },
              })
            }
            title="Access paths by state"
          />
          <BucketCard
            buckets={summary.privilegeObservationsByRiskType}
            onSelect={(bucket) =>
              onPivot({
                tab: "privileges",
                patch: { state: null, risk_type: bucket, severity: null, observation_id: null },
              })
            }
            title="Privilege risk types"
          />
          <BucketCard
            buckets={summary.privilegeObservationsBySeverity}
            onSelect={(bucket) =>
              onPivot({
                tab: "privileges",
                patch: { state: null, severity: bucket, risk_type: null, observation_id: null },
              })
            }
            title="Privilege severity"
          />
          <BucketCard
            buckets={summary.postureGapsByGapType}
            onSelect={(bucket) =>
              onPivot({
                tab: "gaps",
                patch: {
                  state: null,
                  gap_type: bucket,
                  gap_id: null,
                  service_account_join_key: null,
                },
              })
            }
            title="Posture gap types"
          />
        </div>
      </Panel>

      <div className="mt">
        <Panel
          sub="Materialized (:CloudResource)-[:GRANTS_ACCESS_TO]->(:ExternalPrincipal) counts (#5643)"
          title="S3 external-principal grant posture"
        >
          {grants ? (
            <GrantPostureBody grants={grants} />
          ) : (
            <p className="t-mut secrets-iam-empty-note">
              S3 external-principal grant posture is omitted when no graph grant reader is wired for
              this deployment. Reducer-owned secrets/IAM counts above remain authoritative.
            </p>
          )}
        </Panel>
      </div>
    </div>
  );
}

function BucketCard({
  buckets,
  onSelect,
  title,
}: {
  readonly buckets: readonly SecretsIamBucketCount[];
  readonly onSelect: (bucket: string) => void;
  readonly title: string;
}): React.JSX.Element {
  return (
    <div className="secrets-iam-buckets">
      <strong>{title}</strong>
      {buckets.length === 0 ? (
        <span className="t-mut">No bucket counts returned.</span>
      ) : (
        buckets.map((bucket) =>
          bucket.bucket.trim().toLowerCase() === "unknown" ? (
            <div className="secrets-iam-bucket-row" key={`${title}:${bucket.bucket}`}>
              <span>{formatSecretsLabel(bucket.bucket)}</span>
              <Badge tone={stateBadgeTone(bucket.bucket)}>{fmt(bucket.count)}</Badge>
            </div>
          ) : (
            <button
              className="secrets-iam-bucket-btn"
              key={`${title}:${bucket.bucket}`}
              onClick={() => onSelect(bucket.bucket)}
              type="button"
            >
              <span>{formatSecretsLabel(bucket.bucket)}</span>
              <Badge tone={stateBadgeTone(bucket.bucket)}>{fmt(bucket.count)}</Badge>
            </button>
          ),
        )
      )}
    </div>
  );
}

function GrantPostureBody({
  grants,
}: {
  readonly grants: SecretsIamGrantPosture;
}): React.JSX.Element {
  return (
    <div className="secrets-iam-grants" data-testid="secrets-iam-grant-posture">
      <div className="grid g-4">
        <StatTile
          color="var(--teal)"
          label="Total S3 grants"
          sub="materialized edges"
          value={fmt(grants.totalGrants)}
        />
        <StatTile
          color={grants.publicGrants > 0 ? "var(--crit)" : "var(--teal)"}
          label="Public grants"
          sub="wildcard / anonymous"
          value={fmt(grants.publicGrants)}
        />
        <StatTile
          color={grants.crossAccountGrants > 0 ? "var(--med)" : "var(--teal)"}
          label="Cross-account"
          sub="external AWS accounts"
          value={fmt(grants.crossAccountGrants)}
        />
        <StatTile
          color="var(--blue)"
          label="Service principals"
          sub="AWS service grants"
          value={fmt(grants.servicePrincipalGrants)}
        />
      </div>
      <div className="secrets-iam-grants-buckets mt">
        <StaticBucketList buckets={grants.grantsByOutcome} title="Grants by outcome" />
        <StaticBucketList
          buckets={grants.grantsByResolutionMode}
          title="Grants by resolution mode"
        />
      </div>
    </div>
  );
}

function StaticBucketList({
  buckets,
  title,
}: {
  readonly buckets: readonly SecretsIamBucketCount[];
  readonly title: string;
}): React.JSX.Element {
  return (
    <div className="secrets-iam-buckets">
      <strong>{title}</strong>
      {buckets.length === 0 ? (
        <span className="t-mut">No bucket counts returned.</span>
      ) : (
        buckets.map((bucket) => (
          <div className="secrets-iam-bucket-row" key={`${title}:${bucket.bucket}`}>
            <span>{formatSecretsLabel(bucket.bucket)}</span>
            <Badge tone={stateBadgeTone(bucket.bucket)}>{fmt(bucket.count)}</Badge>
          </div>
        ))
      )}
    </div>
  );
}
