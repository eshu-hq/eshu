// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture

import "testing"

func TestClassifyAccountEnvironment(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		alias       string
		orgUnitPath string
		tags        map[string]string
		want        string
	}{
		// Positive PROD cases
		{name: "alias_prod_suffix", alias: "acme-payments-prod", want: AccountEnvProd},
		{name: "alias_production", alias: "acme-production-core", want: AccountEnvProd},
		{name: "alias_prod_numbered", alias: "acme-prod01", want: AccountEnvProd},
		{name: "alias_prd_token", alias: "acme-prd-us-east-1", want: AccountEnvProd},
		{name: "ou_production", alias: "acme-shared-network", orgUnitPath: "/Root/Workloads/Production", want: AccountEnvProd},
		{name: "tag_prod", alias: "acme-shared-services", tags: map[string]string{"Environment": "prod"}, want: AccountEnvProd},
		{name: "tag_production_uppercase", alias: "acme-core", tags: map[string]string{"ENV": "PRODUCTION"}, want: AccountEnvProd},

		// Positive NON-PROD cases
		{name: "alias_dev", alias: "acme-dev", want: AccountEnvNonProd},
		{name: "alias_qa", alias: "acme-qa-02", want: AccountEnvNonProd},
		{name: "alias_stage", alias: "acme-stage", want: AccountEnvNonProd},
		{name: "alias_staging", alias: "acme-staging", want: AccountEnvNonProd},
		{name: "alias_sandbox", alias: "acme-sandbox", want: AccountEnvNonProd},
		{name: "alias_test", alias: "acme-test-east", want: AccountEnvNonProd},
		{name: "alias_uat", alias: "acme-uat", want: AccountEnvNonProd},
		{name: "alias_nonprod_single", alias: "acme-nonprod", want: AccountEnvNonProd},
		{name: "ou_nonprod", alias: "acme-payments", orgUnitPath: "/Root/NonProd/Payments", want: AccountEnvNonProd},
		{name: "tag_staging", alias: "acme-payments", tags: map[string]string{"env": "staging"}, want: AccountEnvNonProd},

		// Ambiguous / non-prod precedence cases (MUST classify NON-PROD, NOT PROD)
		{name: "non_prod_hyphenated", alias: "acme-non-prod", want: AccountEnvNonProd},
		{name: "non_prod_underscored", alias: "acme_non_prod_billing", want: AccountEnvNonProd},
		{name: "pre_prod_hyphenated", alias: "acme-pre-prod", want: AccountEnvNonProd},
		{name: "preprod_joined", alias: "acme-preprod-01", want: AccountEnvNonProd},
		{name: "staging_prod_mirror", alias: "acme-staging-prod-mirror", want: AccountEnvNonProd},
		{name: "dev_prod_clone", alias: "dev-prod-clone", want: AccountEnvNonProd},
		{name: "ou_non_prod_overrides_prod_alias", alias: "acme-prod-like", orgUnitPath: "/Root/Non-Prod/Workloads", want: AccountEnvNonProd},
		{name: "tag_non_prod_overrides_prod_alias", alias: "acme-prod", tags: map[string]string{"environment": "non-prod"}, want: AccountEnvNonProd},
		{name: "conflicting_tags_non_prod_wins", alias: "acme-shared", tags: map[string]string{"env": "prod", "stage": "staging"}, want: AccountEnvNonProd},
		{name: "ou_space_non_prod", alias: "acme-payments", orgUnitPath: "/Root/Non Prod/Payments", want: AccountEnvNonProd},
		{name: "ou_space_pre_prod", alias: "acme-workloads", orgUnitPath: "/Root/Pre Prod/Workloads", want: AccountEnvNonProd},
		{name: "alias_space_pre_prod", alias: "Acme Pre Prod", want: AccountEnvNonProd},
		{name: "alias_non_prd_hyphenated", alias: "acme-non-prd", want: AccountEnvNonProd},
		{name: "alias_pre_prd_numbered", alias: "acme-pre-prd-01", want: AccountEnvNonProd},
		{name: "alias_nonprd_glued", alias: "acme-nonprd", want: AccountEnvNonProd},
		{name: "alias_preprd_glued", alias: "acme-preprd", want: AccountEnvNonProd},
		{name: "tag_space_non_production", alias: "acme-core", tags: map[string]string{"Environment": "Non Production"}, want: AccountEnvNonProd},
		{name: "alias_non_live", alias: "acme-non-live", want: AccountEnvNonProd},
		{name: "alias_lower_env_space", alias: "acme lower env", want: AccountEnvNonProd},
		{name: "alias_not_prd_slash", alias: "acme/not/prd", want: AccountEnvNonProd},
		{name: "alias_nonlive_glued", alias: "acme-nonlive", want: AccountEnvNonProd},
		{name: "alias_prelive_glued", alias: "acme-prelive", want: AccountEnvNonProd},

		// Negative / UNKNOWN cases (no false positives on substrings)
		{name: "product_substring_not_prod", alias: "acme-product-catalog", want: AccountEnvUnknown},
		{name: "products_data_not_prod", alias: "acme-data-products", orgUnitPath: "/Root/Products/Analytics", want: AccountEnvUnknown},
		{name: "reproduce_not_prod", alias: "acme-reproduce-lab", want: AccountEnvNonProd},
		{name: "reproduce_only_not_prod", alias: "acme-reproduce", want: AccountEnvUnknown},
		{name: "neutral_security_archive", alias: "acme-security-archive", orgUnitPath: "/Root/Security", want: AccountEnvUnknown},
		{name: "empty_inputs", alias: "", orgUnitPath: "", tags: nil, want: AccountEnvUnknown},
		{name: "unrelated_tags_ignored", alias: "acme-core", tags: map[string]string{"owner": "platform-prod-team"}, want: AccountEnvUnknown},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := ClassifyAccountEnvironment(tc.alias, tc.orgUnitPath, tc.tags)
			if got != tc.want {
				t.Fatalf("ClassifyAccountEnvironment(%q, %q, %v) = %q, want %q", tc.alias, tc.orgUnitPath, tc.tags, got, tc.want)
			}
		})
	}
}
