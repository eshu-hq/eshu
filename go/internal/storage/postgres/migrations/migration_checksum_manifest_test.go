// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"fmt"
	"path"
	"strings"
	"testing"
)

// migrationShippedChecksums pins the sha256 of every shipped migration
// file's SQL bytes, keyed by filename. It is the per-file companion to
// goldenBootstrapDefinitionsDigest in embed_invariant_test.go: that single
// combined hash catches any drift across the whole set but its failure
// message does not say which file changed. validateMigrationManifest below
// names the exact file.
//
// #7002: 093_cross_scope_completion_queue.sql shipped, was edited in place
// twice (#6785, #6923), and was restored to these shipped bytes rather than
// tolerated as changed -- see checksum_alias.go and
// README.md. That incident is what this manifest exists to prevent from
// recurring silently.
//
// Adding a new migration appends its line here (run
// `go test ./internal/storage/postgres/migrations -run TestMigrationChecksumManifestPinsEveryShippedMigration -v`
// against the new file and copy its reported checksum). Never edit or remove
// an existing line: a shipped migration's bytes are immutable once applied to
// any real database. Widen it through a new guarded migration instead.
var migrationShippedChecksums = map[string]string{
	"001_ingestion_scopes.sql":                                               "054ebcb810faf78c693141834892781be1ce4d22268bed154c16bd5cc9e3dc1b",
	"002_scope_generations.sql":                                              "74a1776523f3a14f27b53e42dc0275248f5774fcc8d4a88bd769922514f29de7",
	"003_fact_records.sql":                                                   "17e98ba4f72588f0913d2ed631e6699c24e52958674b367ca4b9218c1f2a47d1",
	"003_service_catalog_fact_record_indexes.sql":                            "d457f0954990849d4ebb3ce3816de3fe12ec3af0597835539b56ee9d29665761",
	"003a_fact_record_sbom_attestation_indexes.sql":                          "e5aa0e3023d9ccaa6a960f9284b1d3f6215afc20251c491138e9f73f71dc53cd",
	"003b_eshu_search_index.sql":                                             "93480acd3d21b8da7053982b8aa603fdc06f78a0734053a08f8920ae2fe2e1e4",
	"003c_eshu_search_vector_metadata.sql":                                   "c6e381bbd3757bfe24ea083472bba6412aaf39a46706497ebc531ae5848024f0",
	"003d_eshu_search_vector_values.sql":                                     "96879e760cb0075c0b5320f75d6bfaf0847082cc43da936e82cde2dbb2a4707e",
	"004_content_store.sql":                                                  "236862da7ff45760fad77bd97d7bb82d323f0f3509e52032def81da77476b1cc",
	"005_fact_work_items.sql":                                                "1ec8e11fcab1e34bc5655e2a0e72f7d30181d3f3a81e737a85e22adf416b61df",
	"006_fact_work_item_audit.sql":                                           "b31d31cad7f7aad9ebc0362a76ec84243fcd668ab9c805b09f5c255f2a3c10d1",
	"006a_semantic_extraction_jobs.sql":                                      "2552856db5362a1d11bffaca54f5674b5aacf814cde1660910553fac93b369df",
	"006b_collector_generation_dead_letters.sql":                             "36be53827bbf052e18d23d60b91d3ed875397d1191479a9aa0eca4d381e81c01",
	"006b_governance_audit_events.sql":                                       "8660e65d71d05ace9193371e668efa7a0be375f0ae4b3949be37d4ce51a23f58",
	"006c_tenant_workspace_grants.sql":                                       "56809feceb69b3d19260c1d806992c0d32167dd90ee47ee61372cd06b67a7991",
	"006d_generation_retention_events.sql":                                   "09019aa15da75c6e14fa5cc37da89d07ff8f16310c065b06163e27a9dac90a15",
	"006d_scoped_api_tokens.sql":                                             "c8c6097dbfa7eb67e60a8a34b8df138aee480b0416e07221a966e4b904771580",
	"006e_identity_subjects.sql":                                             "e91b954879a36d00434fb45234a9c774745ffcd35a18ee6bf98fdeee2c9211e7",
	"006f_browser_sessions.sql":                                              "8eeb03a2e8796bb3274a37a2ac5e7dd4147a7a5417e4895612717cf2ded6e2f3",
	"006g_identity_oidc_login.sql":                                           "39c497a8111f34f0555d60195198926be02af33fba690a4e76ad22ab40fa485e",
	"007_projection_decisions.sql":                                           "e26be6ea797de0ac67fd9d499401d23d33413541fd2a1c2939e500d0fbbc66e9",
	"007a_admission_decisions.sql":                                           "d2004bb1953ce8a94576020708658f5e0248dea05d8defde9cb3e284bdccfb4e",
	"008_shared_projection_intents.sql":                                      "5b7357f41bb3756f82ca4a677b64dd16c03b41189fce49c1b3cef5d337bed6d6",
	"009_runtime_ingester_control.sql":                                       "65bc89dffd54e7579886fcda0a81b277f7fc256160e705045c9c796562806cc2",
	"010_relationship_tables.sql":                                            "be371c26ed9c8d07d25b528f727b781edd1b3b1c536434b73e636182abe290a3",
	"011_shared_projection_acceptance.sql":                                   "9c0a5f87c1e0087ea6e952e5f8c29744170e0cc21715039c08c1835ee205e9c2",
	"012_graph_projection_phase_state.sql":                                   "b62ab1b524ed08c28d231cded941d1c5ddd605ca1212073801ebb7e5f1477c6d",
	"013_graph_projection_phase_repair_queue.sql":                            "4ebdac09361d255e798f053e15b74cb403f9fca24125027577a241490b3b6a8c",
	"014_workflow_control_plane.sql":                                         "9be1e2752e027d9638c40edadc2c66be610b57b78a51fddfa31cb049c82a791a",
	"015_workflow_coordinator_state.sql":                                     "5037e9419c854f9e78d7e29d7cfc30d56b8f00996ae16843cdd43c8be9eb2a01",
	"016_deferred_maintenance_barriers.sql":                                  "5b0fda14d741e66eec79c15c7347a82aab499913269b8d88ac6518a59b96e262",
	"016_iac_reachability.sql":                                               "2fe477986c80c08349ce740974359f958eedcf6165c8534438b52e87be24ab11",
	"017_webhook_refresh_triggers.sql":                                       "704751513920912dc06ab972528e144456db1ebcaabc49018539b857886f69a1",
	"018_aws_pagination_checkpoints.sql":                                     "1b0c30c95509479d6b43ee4c2a7d2a4f52083c9f56ac9feae493f0bcd90e6765",
	"019_aws_scan_status.sql":                                                "8c837505aa994db10edbc3eee09900912def45076337ed9a8b8858e43f4eaf1e",
	"020_aws_freshness_triggers.sql":                                         "18aceca11da08731626c0dddff252f1c64371e7286ab8e23d66867bce22f4e16",
	"021_graph_schema_applications.sql":                                      "8cd80a1acb91f2e50e7b80ee8ff04ba3de0a9d7acff02c4a5227f49e721a307e",
	"022_vulnerability_source_states.sql":                                    "9e880bda4ed97cbf9dd4c42b9fd4811595d169699975796b824cde6dd48a70d8",
	"023_incident_freshness_triggers.sql":                                    "2cb7863e64c899c60ee64b2d93d43a9f6b53687ea57202ee502affa50a0a447d",
	"024_graph_endpoint_presence.sql":                                        "aa05d754e103f827eed6d5335797defc1d76b3726afd89245768e2b4c97093bb",
	"025_service_materialization_generations.sql":                            "d790722c6901d2424906e58cd65440e7b7bbfb401831bd5a505c36dc75acf409",
	"026_service_evidence_snapshots.sql":                                     "72b686f16657b264923f1a75a6c2f8278631626e5d986ed32215e80a88ad2667",
	"027_code_reachability.sql":                                              "b7c39d775a6236e09e7fe4330b39f674b7f4e5d140ec5fa961d109efbd290986",
	"028_function_summaries.sql":                                             "37873354ab93f9eb02f9835b82dd73352a1777e8d54020a7da0145e5c0ccaf87",
	"029_function_sources.sql":                                               "0b4044dde44228c8658ba8cf06ed9e862e63deda06fec46904c06bee591d27d0",
	"030_function_graph_ids.sql":                                             "5883b6a47ff679c76b2635a7545af9be4a2c68c951ccf4525e4651cf4b2155dd",
	"031_admin_replay_requests.sql":                                          "b1778d76d9d350979907ed7560049ba6f1102c803273a0f7ae8a758985caa2d9",
	"032_value_flow_fixpoint_components.sql":                                 "0adf4f2a3c3f7c1017d593086d7a4a28a9857adbf9237a142a92680fccb4b84e",
	"033_supply_chain_impact_canonical_winners.sql":                          "066ba0e5400bfbcf497b18ba19cfe8e235c838f424d452c6e3e8ca9d3f84154e",
	"034_supply_chain_impact_winners_materialization.sql":                    "e2d20c5830e1aeb5470cf121c32cb297b9fc88bb2577aeee4d20b0130b134049",
	"035_content_entities_repo_entity_idx.sql":                               "b65bff37f07ee3755112bb2e3991245e5148e352cf8a5428d12d5bd41f290130",
	"036_collector_evidence_summary.sql":                                     "172929c082e1acb8b8516ed14598fd47ba94702537a95b8fc1e4ce04f6d09ad0",
	"037_eshu_search_index_terms_doc_idx.sql":                                "aa80f8147aa5924c26d06318fd23cb6da9e6f7f173f1a77eba7988b2c9e3521f",
	"038_drop_eshu_search_index_terms_lookup_idx.sql":                        "52a9a460efc6b0c04040d5c5c3178a6cabbb717d3bbd2226fd0791d588f02975",
	"039_drop_eshu_search_index_terms_doc_idx.sql":                           "16912b55a86a71f63e0085f1b8aec76f6981463ca569b379a71f50b1307b4933",
	"039_gcp_freshness_triggers.sql":                                         "90233ec94cdbf5b34f78a3cff214e740bb8e113f5f4b9d47137642a82b77d800",
	"039a_partition_eshu_search_index_terms.sql":                             "ddaa96f8cbf2c781ec2f384ccb6a79cae188a08dbc9958804d2a2877e1909a13",
	"040_search_vector_build_materialization.sql":                            "bfb2a36f3798530110e2c37978c4f979c7302b4c4af4ba5fc41a00786b08cd93",
	"041_aws_gcp_freshness_claim_lease.sql":                                  "45190373899f3e5ef8816a839706206326fea821b44f401e81aa1c01a4fd75db",
	"042_deferred_backfill_partition_memo.sql":                               "141888636959445a8aa9d45a8f28328459e381bf9838bc3d7cd082a3bee87054",
	"043_dead_letter_poison_idx.sql":                                         "729f4a0544797944d97499a12d8374a3fa77d6f8397bfb3d7ee65919a0d38c76",
	"044_code_interproc_projected_edge.sql":                                  "23862cc5b65d01659798e5fda0fab6e355163d531d60fae38a77053f20f09222",
	"045_code_taint_evidence_projected_node.sql":                             "6cf97ececdec867159517becfc7676bc65d65c35a4e42ff9d1d9b88a98d742b3",
	"046_code_value_flow_backfill_state.sql":                                 "64f7de9fff7a3db9e0cf32e05b7b0951d42637d0efe2e28c498e1c7d7c2ff1c2",
	"047_projected_source_edge.sql":                                          "ba99e43d2eb29106e35af6495c633e27a4daed335846d6de90a71dea94539524",
	"048_drop_graph_projection_phase_state_lookup_idx.sql":                   "ef9996c936a0697ee77f582fc2d0e566dc9edb24a0081fb2fe6b45678478314d",
	"049_drop_fact_records_stable_key_idx.sql":                               "30b184c1367800803453999873a7b8957feb6abde02b0d9b3811e8abd9217ddf",
	"050_provider_config_sealed_secret.sql":                                  "cb058d8ba766d8905f3ccbb36209089d80cef77e476284e6c1bb5be58d69364c",
	"051_identity_bootstrap_credential.sql":                                  "f76e719dc9bc33ed933ec00c11b45b2a50bbeaad98d4afbdd5ddcadc517245fb",
	"052_identity_sign_in_policy.sql":                                        "96c45a7d8ce65e3696e472e78b4f6f16f33e4eb415b65956db117c7d1d65b872",
	"053_identity_local_credentials_must_change_password.sql":                "0b9b4755e923ade7c4b67330092693e2cbc9c064efa08fc54d56e527f04d9af9",
	"054_eshu_search_document_projection_state.sql":                          "1e209cf9517d6f52e854ae913f888008f0e488f1ee31e9a37e852a8ae8ad252d",
	"055_eshu_search_vector_scope_state.sql":                                 "c2644c353d61cf6db49cea42db5319f9d51877a57f667f47da2540a99f96da17",
	"056_graph_node_owner.sql":                                               "2de093c767ece4a2e7d48813a0e677a969c76ea3dd0961982340e2a147ae9435",
	"057_content_substring_index_state.sql":                                  "f0d10012b0bd3f727fe3a3af20cc58866dac6b22337ca0f43d85f6e2bd25d642",
	"058_relationship_reference_candidate_keys.sql":                          "f01100df3313b7ec5879deea5bb179feef52d2968048e25662a6f40eb5975730",
	"059_relationship_family_candidate_index.sql":                            "8e71e22334b8a53b30afa5bd8ff9d5a27c1ab18d3a4b9e925bc52bc428df15ba",
	"060_reducer_input_invalid_facts.sql":                                    "8104445aa81112cd018a0e8469882133bc43d0f62c8160b88096e4ab7e9ddb69",
	"061_identity_token_metadata_display_label.sql":                          "f0a714633aff26cd222b5aafcba959558c4bc84cea32c67810e1d3ed24643141",
	"062_content_entity_name_trgm_index.sql":                                 "f5e959e09bb63fdf650a5bfc7c4749d4d2345ea5f41d4a9db750a0d9c6b021f7",
	"063_identity_github_login.sql":                                          "83c8cde9b28f2d9ac9dca8cf0510e51dbfa1dc3ea73e1652b2dee5e99bdea142",
	"064_code_root_verdicts.sql":                                             "559d57c347e85172e24c094eff30290d6b56e2d41d8636a919fd4e850e2baf50",
	"065_create_documentation_findings_read_idx.sql":                         "3c6aaf70f96f6bbbc71543bfd71ee8be4aaf0a5d66587d07f6fefe4063da95d9",
	"066_create_documentation_findings_filter_idx.sql":                       "00bcc63e21741bd1f8144a7d92d4732e707c1773ea642ada6cf54f04aaf99186",
	"067_iac_active_inventory_index.sql":                                     "a6e056168336f6df7aa2638cec328fa09479b76398148083bae337ade7ebd08f",
	"068_drop_relationship_family_candidate_index_legacy.sql":                "ea19025ad3e27c5dd906144a94b6a703dbe3b1b40242dbf8d748975e3f15e369",
	"070_cloud_resource_owner_page_index.sql":                                "1ead12e3412e47a6078626a62117801ff080b50472a17e5912acff9c73bd0b52",
	"071_cloud_resource_owner_provider_page_index.sql":                       "dd7bf9f850af33ef19bc0e66c35945f9776fa7aad9b90f533139bff1ca2244a5",
	"072_cloud_resource_owner_region_page_index.sql":                         "3ee15533eecb5dbdcefb56362f2a32382e7a792136dd5adedcb84d090f97396f",
	"073_cloud_resource_owner_account_page_index.sql":                        "176bd308c343e03c707dc753e9c96c6bc0e87cd8047b74c27f87fe56851453ef",
	"074_graph_node_owner_backfill_state.sql":                                "e470cb54fe4d94c3c175d80413da00226c0e740eb18fc1ae648f30123e5c0501",
	"075_fact_records_active_container_image_slsa_idx.sql":                   "9f676bee600092b58f8f65519edcab64d3e195935fb158772be0efe8f8dc37ad",
	"075_kubernetes_live_pod_template_object_index.sql":                      "c7534fcdc187626be1f8b0ffba3bf4ea8b48eec4bd943cc5f5c7c2d8b2a16463",
	"076_crossplane_satisfied_by_redrive_state.sql":                          "d2a33e9b5afba0c9dd372813a3543cbd2ffc5f55beb69f5783b706f736bdc4e1",
	"077_content_entities_k8s_select_partial_index.sql":                      "2761d40c457cd6c2e10da3e6a685950a7b5dd01674813759a13f99de67490cc0",
	"078_cicd_run_watermarks.sql":                                            "263fb67adb47a07fd0b4f259cc47926187e84e16cfe818f1cba805ec9b3c6b4b",
	"079_supply_chain_runtime_filter_workload_index.sql":                     "95ad777975cbac342404af85509dfd21889938b5024f9410494418c607155683",
	"080_supply_chain_runtime_filter_entity_keys_index.sql":                  "ca86d8628f79f1e8f61129a23336870e40e50f5e99d4c293ef34f98a3fd752b9",
	"081_fact_records_active_container_image_ci_idx.sql":                     "3d6cd7fad61dcf814c41673295d4745a3526e348f3ebfcdf84511c2648c05563",
	"082_fact_records_active_container_image_ci_run_repository_idx.sql":      "375b8600c6ffb58592998db182c5dc9a016aba3f7d1a50270b35e4926c894287",
	"083_supply_chain_suppression_expiry.sql":                                "c57f53704e264908d0497d473dd1d3cc90c9c0da0a0e77cf06bcb23f1effde32",
	"084_supply_chain_impact_finding_id_index.sql":                           "9b21c9825fabfe253d9d172ccaef75683f3252c4189e983adab4da47ed36b0f3",
	"085_vulnerability_suppression_lineage_index.sql":                        "907e4e8e32a5363b2dca2009da40ef1fda2df239eac70d6e445df0a2b50d5473",
	"086_cloud_resource_owner_runtime_digest_index.sql":                      "a81361c49185f5b1e369b0d595195a8c82bd6017d4c633b9f5b98d4bc448a4c0",
	"087_aws_cloud_runtime_drift_write_admission.sql":                        "ee22edc0d748a7937f007fc717d6c4c585fab6b36de8f67831d8c276286f5696",
	"087_fact_records_active_oci_warning_idx.sql":                            "6e89b89e2a069f76259a87612dd492430ac4ad0d8f6afbdf887bd0c43e4433ea",
	"088_container_image_identity_cutover_guard.sql":                         "5e880031afdbdc9c3111cb07ca4c79cb40268835bcda55a476d7490349017770",
	"088_reducer_work_item_reopened_at.sql":                                  "21b0de129aeea5b901c164417011b271ede77af02068c5a9ec6e2a68edd0614a",
	"089_aws_cloud_runtime_drift_fencing_token_sequence.sql":                 "304fae99f67fda69a3ff9df9680b720b6694eed5d5184f077dd290a01714c18d",
	"090_fact_records_aws_cloud_runtime_drift_fencing_token_idx.sql":         "9982a0d3be48e3a53d8ad157c8eba29ebf16327752fd3d41791679341d4d4861",
	"091_ingestion_scopes_active_state_snapshot_index.sql":                   "a10fdb3bab8c2adb7ebfabb440951bae350721e4b4cbe490375535a5ae355cdb",
	"092_container_image_identity_support_store.sql":                         "51087593ff2ef2636a9296b74b4975fafd3f982233abcd5cee37cb1a407ed7e5",
	"092a_container_image_identity_support_current_view.sql":                 "011766e601f76cfd23d5c0ed765b72f416faff748bd252478ca26edf7d0cd5bd",
	"092b_container_image_identity_current_facts_function.sql":               "d45022900f9e8ef5028b26521a72d32ad8a4f390d8762dcb60ef73f2557229ce",
	"092c_container_image_identity_current_support_facts_function.sql":       "2cf905d5a3ce3552809eab72c78dfc7ff015b1d46c6c673f209d3fb61a5343a5",
	"093_cross_scope_completion_queue.sql":                                   "c95cae2762bd4d0d42da4720eb0ad5545d2d032914bded15a65ab01acb92ce42",
	"095_cross_scope_completion_upgrade_seed.sql":                            "2dc5e0788a93b8996b455311d0032b5e8d7a154bfeafa43598441b6d0e6c85b6",
	"096_provenance_edge_identity_upgrade_seed.sql":                          "0a0923fc11d61ab76a8e107615877b1541f69aa7a3a5fb487bc967bbcdef1230",
	"097_container_image_identity_strength_precedence.sql":                   "cd627c7f1fb9ea13722ebf68813e87b69b29eb012056c15e881c995dbaf7e238",
	"098_shared_projection_unroutable_intents.sql":                           "94b84ef52c3e19aa5424d16ad415f4d61bdbc601f91f7a1352ce5f79e1f28b92",
	"099_fact_records_keyset_index.sql":                                      "be0207ec43cb85ee090cfa8eb24f9284d931a79c506a36e3b83eff32e5b38f3d",
	"101_code_reachability_entity_repository_scope_generation_idx.sql":       "d05c869fc30e9773588b79cf4af0f73eaf0801b0149d0a7572ad76e0900c61d2",
	"102_drop_code_reachability_entity_repository_idx.sql":                   "d02db74099ad22de56221c7b23253b8c76be312272ea7091aeddf899c6ad6f18",
	"103_code_reachability_entity_confidence_rank_idx.sql":                   "6ed43ed5c1519340b332e6ee77ae3122574fe64af8932b2ead599b855b0c0daa",
	"104_content_entities_language_type_idx.sql":                             "71951e38cb1740fc43178978b402ab234d7bed43a93d197814100ad242b4e668",
	"105_fact_records_identity_epoch_idx_v2.sql":                             "ee9513e5d7aa021c1b095c1fa7943b737363a483e7633ee6bc64187ba600f259",
	"106_drop_fact_records_identity_epoch_idx_legacy.sql":                    "20af4ebcafe3b90e5e1a2480bc6b9b206f58ea647fbe29c5cbd241518e561fd7",
	"107_content_entities_language_type_path_idx.sql":                        "d9d03dcbec673eeab64d6935782f1034155940682109b251b4f65e44759913a2",
	"108_shared_projection_generation_pending_index.sql":                     "7d413d037640fa752d76308bc5fa62c82dce1f642955518a53120616e1a24183",
	"109_infra_resource_entities.sql":                                        "c5c9d5f338eca77a594d38faabf9d9855069656931199421bd90d838212767e0",
	"110_reducer_readiness_waits.sql":                                        "62769246200e64d81b958dd5c003e0192fe2e2ce6e60c234f717e4ef4e1132d1",
	"111_code_function_fingerprint.sql":                                      "e3cb2e11f5be16a922280aadec7ee8a7a36efb7c3936fd58b5dc8f760c8dde15",
	"112_value_flow_refresh_producer_domains.sql":                            "2c20ac3e6bf3be3008d9b08bdfcae0a32358cff4d6b7938444500a048c8b6d21",
	"113_fact_work_items_cross_scope_source_v2_idx.sql":                      "9edb25c035a98b7a91c7d6a2005ab7ef6ff0a3371589f8fa20392bfbb6b9d3cf",
	"114_drop_fact_work_items_cross_scope_source_idx_legacy.sql":             "55862c8bcae2bb1703015484c98a0384094c69e8be0064010536a8dcb57c472f",
	"115_value_flow_refresh_global_seed.sql":                                 "801394d91de9c57b8c8a67a5175684ca1268aa14ed91ab928bf0beb22af20ef3",
	"116_value_flow_refresh_global_canonical_phase.sql":                      "cd41a402f2ff315dc7298db3928080756b5caafea2cacb4e4365bdb6ab976d14",
	"117_code_function_fingerprint_shingles.sql":                             "6ab84e81d1b25ddc859d609967823df2182d81c8bf749f32e394261b7520cd38",
	"118_cloud_resource_retract_liveness_index.sql":                          "84ed38d835b1f18627bb02d21324e4ec2f4ba62921088c2b082988238325beb2",
	"119_cloud_resource_retract_liveness_stats.sql":                          "694473c935571008ca27b3891a81b283550b5b21f4f542a8f1e5d55212b9c9c7",
	"120_value_flow_refresh_code_function_summary_producer.sql":              "a5c555ba32b1f2b2e8f873a41175f739db2d5e18a44dc662638c60ba57cd6cbb",
	"121_fact_records_content_entity_dependency_variable_repo_idx.sql":       "25d345d5212ac7951e45a4e3e2a447f8a5665f8a0743085a8697ec54c94d1504",
	"122_fact_records_documentation_source_only_idx.sql":                     "2cf12a55d9dc670509d6705e87580fd0a3c3743e9f11323e08cc3867352e3527",
	"123_fact_records_story_support_kinds_idx.sql":                           "61781d5dba75ac28a370df8f106dd5bbf96cce2b6f22e64897636af82eb0aeb8",
	"124_fact_records_documentation_semantic_target_refs_idx.sql":            "78b76f88b0983ae492bb4a75c34a3db3081611a0147a6d8e5abdeae03a98b0c0",
	"125_shared_projection_acceptance_generation_key.sql":                    "9f2be191577597e10b8368e93fa236e376938f74d1515efa92f5f4c081341152",
	"126_service_materialization_generations_scope_column.sql":               "9ab0b6b4ab80dd2bfe0c62ce1fa57b0ba0e2df85b66bf290523e4933830544d6",
	"127_service_materialization_generations_scope_backfill.sql":             "1b1b2c21aa1406665f8ac2b454c68078108648871c2fb410ebc0055670c19cc8",
	"128_service_materialization_generations_active_service_idx_rescope.sql": "f8ddb06aa069045b344f4fe745d4e18325609c25e14ced9a153c9f6034e723c3",
	"129_service_materialization_generations_active_service_idx_v2.sql":      "7b66638deffb248ab10b0d1658f515791b1c5fcc170df1bd748e7437c4e75a40",
	"130_projector_scope_claim_fences.sql":                                   "b3045983192db8dd1272264ce5032266499bb5c8bdf2ada76ad4c45c834c4861",
	"131_fact_records_semantic_code_hint_order_idx.sql":                      "22139251d3ed5043f67470c3e02a33372a715be0e42c69039342216cfddbe6b4",
	"132_content_entities_repo_path_start_idx.sql":                           "681093c7964f1b0216ef3691f30a12f7e7446cc267c8ee72427cd2eba98e4aa3",
	"133_repository_entry_points_index.sql":                                  "dbf7377d24a5f67c5e9368df775aa941822e89b0008ade26c58a600e67a7b67d",
	"134_content_files_relative_path_trgm_index.sql":                         "ef395de0a2c1ad86fcbc1f82abcda08c83e689508a1197d6e2848695978a8e41",
	"135_content_files_relative_path_trgm_index_lifecycle.sql":               "c98cc20840bda7de6df8b7745b1f2ce93a8323469265c6b51043dd7764f8c268",
	"136_changed_since_link_ledger.sql":                                      "36f729b946cda5fdbf10a4be17cc7a464379a67843c33397e5e4da2570a01567",
	"137_content_files_repo_path_pattern_idx.sql":                            "d97673a1f5e508670a363ce5155e3fb3e15d63420ffe118872daef58807dce04",
	"138_content_file_secret_lines.sql":                                      "5120eb3707f30206b4557c37981e6d6cce0b14a1fc4712a6924bc8367e01ff11",
	"139_package_manifest_consumption_keys.sql":                              "c44439104659962562485125ce372423f743dc37dec1a4170a8ccfd21970bfcf",
	"140_supply_chain_readiness_target_indexes.sql":                          "67042ceca9792d2bea05e8ff4abe884d2ecad8b6edb36144223cb8768cea6464",
	"141_supply_chain_readiness_sbom_component_index.sql":                    "d0be4897b8c773657b31bd147a2db9369992db13d1a6ba8ad77853fd3b30995c",
	"142_supply_chain_readiness_package_registry_index.sql":                  "5a5f8ebeaaf99dea3d2be00ac47b39eab5de743760dad89660430107bb155f22",
	"143_package_registry_identity_keys.sql":                                 "a8d4b79db352c1b4434bd71cb815a9e6d8b72b4aa6a2ec5e4e3589dac64d1d64",
	"144_supply_chain_readiness_sbom_warning_document_index.sql":             "5bc9a0ad53931b790be24fa386d2bcfea7d0834c75a2e88c384604220f6a163f",
	"145_fact_records_workload_names_scope_idx.sql":                          "b6324f1ce50b6652ffad539731049b9df3583c3fba6ecc87c0bd8cfb4ab35a18",
	"146_fact_records_content_entity_key_idx.sql":                            "ab4bfed0c498b2d7197fc44ac8218af7785da8ca451f38f717b5cf6d400ccdca",
	"147_fact_records_file_key_idx.sql":                                      "1875369ec8e18479b623805cbd0c480fbd700e6fc88184e393fbe98ef5c996fd",
	"148_scope_generations_delta_baseline_commit_sha.sql":                    "6ade9953fb931e663a6214c087126503b800fb53be3a5e450dc384916cff692a",
	"149_scope_generations_projection_write_started_at.sql":                  "f7b70eccddfda88d7a7cccd6f05bb7dc018385f7a3e4d6aba309ded2ef6faf2a",
	"150_scope_generations_fillfactor.sql":                                   "1940e7704bafd315392b977b73c2234396769b709e328527e78fdef3290af176",
	"151_code_fingerprint_band_entity_idx.sql":                               "c80c6e8d0babf06d3129aec92442a95ee2af292511acede674377b60774627e2",
	"152_fact_records_story_support_link_repo_idx.sql":                       "7d5fc1d03f7da6eb624816072482e8328b61df46deba24db79d525615f6b3ae6",
	"153_fact_records_os_package_purl_prefix_idx.sql":                        "e0d3f77c4fcce49aa26237ee98e5e554e1847046ba0bbd78bf81e82fff5d406e",
	"154_supply_chain_impact_write_admission.sql":                            "2a05a584283468b2b00c146a9788c9c9cb8f5ab8d1a0464a51deaae087824cad",
	"155_fact_records_story_support_issue_idx.sql":                           "16a1baf628fda38c27a51dc47d18b8f784663034ecb38ac743c0554ddd3d9f6d",
	"156_graph_projection_phase_state_generation_idx.sql":                    "91f93931536c97e784020a81f2ffe97fc17e591feba15c2740da53792e63c5a1",
	"159_fact_records_content_entity_dependency_legacy_gap_repo_idx.sql":     "71194f58eecc3db3fd557fcfda3ac54911503edff8a129147986bdcaf25b2680",
	"160_activation_obligations.sql":                                         "247a2cecb4c3106af5d195e35ec9987a301a4e60496058e48e8de7663ad3452d",
	"161_status_summary_snapshots.sql":                                       "9730c569ac9bef516692626b7346828db9e7dc6e011d653ae8df139549833ac6",
	"162_repository_reindex_requests.sql":                                    "cf9866b90bd6c4f07befda7522e2050b307758fa1104f3128bfe72188c911035",
	"163_producer_activation_obligations.sql":                                "303f3fee9fd0f7cfe97830eafa479f44465120cae9b89a7883248c7ff9d1bdad",
	"164_content_entities_repo_language_type_idx.sql":                        "4adc34c63d787d23066b0f9ab1943908564eb87ef212007fc10114a34372c82b",
	"165_phase_state_quiescence_gate_stats.sql":                              "764c584ebfd2ff8527a299a928a3ade5e3ed14130e01d033ebe6a2aa862b79b3",
	"166_repository_selection_observations.sql":                              "a54e3077dc6c78c13362c8fcf462d01a6aa6a19483b5f57ec46cd0484088c2c7",
	"167_unroutable_intents_generation_idx.sql":                              "dc4fdd29cd33dba04c920dbc4353cb54b152dc50860e5ddf4ebb117debd19c8e",
	"168_webhook_refresh_triggers_claim_fencing.sql":                         "67f9b9e1af559735d3ed01f42109145f7bfe383c9480b4bf20d5d29fa80bb4f0",
	"169_content_files_generation_id.sql":                                    "28871f0d7b0bc493b3d22949ac475b98129bc3668fe93e1d1409543714a3878b",
	"170_config_artifact_read_model.sql":                                     "f25d144e5b909493dddee8049da9ff625b0484b6593f3842c787933a9ad033f4",
	"171_drop_content_files_language_repo_idx.sql":                           "d5bb50ad6d988abb5d6f42db1db05da870b445fc35c5827ffc7ee2d56e641d9d",
	"172_content_files_language_covering_idx.sql":                            "fe9f470d6d118331e6ebb4c03d9b8c7bbe3965434a516b8bab73725b467f6221",
	"173_content_files_language_covering_idx_vacuum.sql":                     "2a54d879fdcc791fd6d6f395dbeccaaae87186c03186a9eca1c46b6d33207a49",
	"174_content_entities_repo_language_type_path_idx.sql":                   "955e31f0ac020dd739bd0e1344d59ef349a5069aacb478f231e6de36f257337e",
	"175_eshu_search_index_documents_bm25_posting_idx.sql":                   "db91a5836b145873d46eb21d839182971b5bca2584f0fd9eeee1cabdd70bcc4f",
	"176_content_files_content_lower.sql":                                    "339ef82a041efb0db7ba973f4115b620b7a67ea9c8eaa490cf4ebb1d177ba06d",
	"177_content_files_content_lower_trgm_index.sql":                         "726c1596f048f184811f10164ed3d46b9b68399502787fc66d0585d294bec27b",
	"178_repository_selection_observations_gitlab_group.sql":                 "70ce8056bd1856d9b4a27a3772984802b2d99b805f8f7aaa09576b3b5b9cac5c",
	"179_shared_projection_intents_acceptance_completed_idx.sql":             "1108819d30633e645bf7287534a2a6fc91400cf11ff8fabae8037a3dcc36cf16",
	"180_fact_records_terraform_state_resource_arn_idx.sql":                  "0eb89b9d851fc731224c80b3fa8674fa722d3ef3a3ac7937d6bc6dd8952bb9e2",
	"181_fact_records_package_manifest_consumption_backfill_idx.sql":         "d9ba71b20022cfb321d77181aa465754187bac17c5a1076d6432e562b25076f8",
	"182_package_manifest_consumption_keys_partition_idx.sql":                "08b852822dae0555f3475966981c6a6aef64efdd3eb4d3823437ad72b62413d0",
	"183_package_registry_identity_keys_partition_idx.sql":                   "dc784b6459fb47fc0dd7314a78147f73a69dfea5d66e863d5ea9a13ace4a7087",
	"184_workflow_claims_failure_classification.sql":                         "cc8b7756dbc15bfd0d95c71b2f9fd8745606c1db714f16ba286ee5bfc3ecf3a2",
	"185_workflow_work_items_failure_classification.sql":                     "7e1e00a2ea37f2d6c05617a1056ccd256d99c877ec24d108fa96896c8a020922",
	"186_content_files_version_fence.sql":                                    "5fd17a40df14430b1e275ddda06ba9c091a13621e8edac85c273513424e96999",
	"187_config_artifact_content_versions_seed.sql":                          "67130b5d0ea40f0d2a94c33f6a84122ca6cbd94a728bea38960a1a739762f343",
	"188_relationship_reference_candidate_keys_drop_fact_fk.sql":             "47bf1714114365b0f6e9dced1e2db4d7a8585b777977866ef9525a886182533f",
	"189_package_manifest_consumption_keys_drop_fact_fk.sql":                 "80136c74138b8406a909034c559336339a95e0ee9b8bdd2ff05b4531f6467175",
	"190_package_registry_identity_keys_drop_fact_fk.sql":                    "9aed89601e235a4ba5ce133b9b19b4049ffe3f74737e4f6d8176babccd005412",
	"191_eshu_search_index_terms_drop_generation_fk.sql":                     "816790778346a3bbf1bbc713450e69b6c1f30bb71dcc2f5d2d4570d2306f10f8",
	"193_deployable_unit_reopen_fingerprints.sql":                            "9290e77a2f233339cbb93d130f04da0235cbab2727ea31799c2b6c0c3635a9b1",
	"194_fact_records_changed_since_live_keys_idx.sql":                       "de64149358fec367e8b7afa55e5547347d604d323cb4fa407adb11ce3eb1cbe4",
	"195_fact_records_changed_since_tombstone_keys_idx.sql":                  "db6edc033fb43bc0872b193209090c6d1a49f4e9a0e1eb77f473e227d54ccd6e",
	"196_fact_records_documentation_collected_target_refs_idx.sql":           "f13c388c88db6eb6604cced57c46097e951d92457bb3c16b09afd2d68e023fa6",
	"197_content_file_ref_deltas.sql":                                        "39e727d1701596d21b16bc471f765c31cf24501aee3ed20b3ed50269e1341aab",
	"198_deployable_unit_gap_admitted_anchor_idx.sql":                        "2a14dff1690d18182cd1473a498d7928ca608b5508340402d73b9e086ff1c47b",
	"199_repository_selection_observation_classification.sql":                "4000f65e175b5c9e4e4e72022d248765eaaddb2966375a60d05adc1d262ffd8c",
	"200_repository_selectors.sql":                                           "b72862bc2a8bc0ddd7d5375e1719e0e44ce79753638b3c964dd09b77ad0085fd",
	"201_workflow_work_items_claim_class_columns.sql":                        "c786a32db2ef86d7c3945e3e4dae44b7eb216c60bdfe6c205fcb18822fcb1214",
	"202_workflow_work_items_fair_claim_idx.sql":                             "315d17d93779c73fb6402c31bfb67affe203d3a0b52b33c46d6e53bf483ef188",
	"203_workflow_work_items_claim_order_idx_drop.sql":                       "d213b724d99cb0445fdc0449e266bb98b6b5678afac379c275489f8d4d3ca38a",
	"204_workflow_work_items_claim_class_backfill.sql":                       "33d4e82ba8e1491de4bdb258e54d947eb99d15eb8699d647a1f74db39f7d4aaa",
	"205_workflow_claim_pacing.sql":                                          "7bbf1448bf2746fff2456b4d2256a8160cacee3dd8f491c50169eb5106f03de2",
	"206_component_quota_windows.sql":                                        "742d2bb81b3415a2024585ff61ee6eb37f5ddce036e6ff13dbb905aa72330208",
	"207_repository_retirements.sql":                                         "7776852a103ef9a9c2b5db24beef2065614a1355405d344d35d8a17844eb590f",
	"208_repository_retirement_graph_capture.sql":                            "5a9c3a6479a5c9883b34c5bbd2991025b3f2a0d69d0e94e3095f4b315d9f2443",
	"209_partition_lease_claimed_at.sql":                                     "cdab9f7fd61365dc94ae065fdf232ca342b66a1aa349c3b4c77eb4b47e2618cb",
	"210_scope_generations_delta_union_base_commit_sha.sql":                  "a7cd14f10e5846168063b4d85ddb95b895dfc4214c63326c354963b5a3445af5",
	"211_workflow_work_items_failed_terminal_instance_idx.sql":               "a34ba2f2d72d825fccfbf535c5e1b5174c32d6d2a75aff98827479fddb1ebe97",
	"212_supply_chain_identity_workload_trim_index.sql":                      "79be4ac3c18c804ff74db54363653b286d041787ea5249d85ce1c58718b0f2fb",
	"213_supply_chain_identity_entity_trim_index.sql":                        "ce9f790cce8fd1ea159fffe47a965d0d31687730ce9fa31e5c83f17ac9d1097c",
	"214_supply_chain_catalog_workload_trim_index.sql":                       "339a0c949e63ea776c72599253f6de6c70cbb4d5f92f5d9578676424da808a19",
	"215_supply_chain_catalog_service_trim_index.sql":                        "5e05cdffe7c16ac88bfe2f6f962143679f8ea4552a43a31f4d2453ccb081e64e",
	"216_supply_chain_cicd_environment_trim_index.sql":                       "640d14c8941d609981c849205412f08659f1a97497f60a527eb70606ff200955",
	"217_fact_records_vulnerability_affected_product_criteria_idx.sql":       "2c32b098728927463c894cb892ec39ce2270ded1eb5c10e1f99703ae3d092cdc",
	"218_fact_records_supply_chain_impact_package_id_idx.sql":                "11f033cbd5a62fd14b8b3c4af382a9af4fdb3566b6f83c20a0613d8d8bf9f305",
	"219_fact_records_package_version_purl_idx.sql":                          "3c717a6960e66631c4f4c4ea84c84464f542d73ad112dfd9d010df3705e37c8a",
	"220_fact_records_security_alert_cve_id_idx.sql":                         "0f9f26baf0e289a5af68d937b595f174b0caa798dfa8cfaae09922290e7417a5",
	"221_fact_records_vulnerability_hint_advisory_id_idx.sql":                "81ea71de87b3f58963f3f7adbe4d4f41e97f1f3bff22131ee1f7d47823740e42",
	"222_fact_records_oci_image_digest_idx.sql":                              "1778fd58f3608a185abe15165d2283b0173cd73b1ea0b63fc2a9b8b8a9e6686c",
	"223_fact_records_oci_tag_resolved_digest_idx.sql":                       "2a24b91e2853799d8f6858f7b8a5a141f389fb7a27cceb1a8eb6bfc04786cfb8",
	"224_fact_records_oci_referrer_digest_idx.sql":                           "6caf7e077a41dc5c0f0b5ccb866650f5304102ed17b99121f1c1ab6d975b5f66",
	"225_fact_records_supply_chain_impact_payload_scope_id_idx.sql":          "bccb303f54b7a74f8daa25049f9b5c1f285baa637a2fa81e8c394d05a0dd0439",
	"226_fact_records_vulnerability_suppression_active_scan_idx.sql":         "b1a60126a5b217ec50bbfa0d69a8355e5156a85e7f3b9b1ed4eeb811f1f20366",
	"227_fact_records_platform_materialization_active_scan_idx.sql":          "af41ec3dd2caf1e86994c04ab013f4c6e08feff0f7877a111a5b998e2b6307a5",
	"228_fact_records_jsts_reachability_repo_file_idx.sql":                   "3cb2d7b391b74a10f9086f6e15b431e1b8d3e568fbf33b096063b5b5e8c4e176",
	"229_fact_records_supply_chain_impact_foreign_key_guard_idx.sql":         "57beb1e0a5c459da66f8e338433d31303729a86e2ba63269fd4acef901a731dd",
	"230_security_alert_target_read_states.sql":                              "6d848dedd4024f28d4848de632e263383a2358826d085b60eb3d8971dd690a77",
	"231_collector_terminal_failure_acknowledgements.sql":                    "f39329efc298dbec76794bd5e1ae1fb169b838f5ad50bb1a2102f53da4b5fbcf",
	"232_security_alert_fanout_cursor.sql":                                   "49bd87adaf704be56a33494cc2c342e7b957c81b109e8a496b61107e79a44ff7",
	"233_workflow_work_items_security_alert_scope_updated_idx.sql":           "82731d1e46a7a065903e3a9d704bbedb75e65b88215f9a453147e51b35b81e00",
	"234_content_file_secret_lines_policy_version.sql":                       "91fb6bd5ca82f6fd53c881c323d26849a1d7f9c812896ab2d0a84c034c194431",
	"235_content_file_secret_lines_marker_policy.sql":                        "83d7f5de97f9e0c6dfac46c0c532e7ceb5287b458f690156232317ca0e9613d2",
	"236_cicd_actions_deliveries.sql":                                        "67c04b59ae48fae05ca4da8f31725c9e6b17f5787d9a2b5f69f08e6fabace809",
	"237_content_files_fillfactor.sql":                                       "0675f7de75400e00a3a0f8540ddeb0b6791df377b5aef1355dac88c3d4158f9f",
	"238_incident_freshness_claim_lease.sql":                                 "62274f7b57f8d680f4c1c2197a290235473c0ce1bf7f32b9ab78fc36f1f2e612",
	"239_incident_freshness_claim_lease_backfill.sql":                        "f4ac5392a4a812ef4663acab67826c8730e47a03d0fb89f0153810e6e2d388bb",
	"240_fact_records_vulnerability_active_package_lookup_v2_idx.sql":        "8616f1d3317e32f6a7c7828dd0860ab3db1a42c4105dcfed6a6b936a605db9c0",
	"241_fact_records_vulnerability_active_purl_lookup_v2_idx.sql":           "a405afdcc1a2fe3a167107102cd2670cea061f44962ce5e019919462447a0255",
	"242_ecs_runtime_service_arn_index.sql":                                  "edbcfbb5682b4a7ce9aa58375522232461af0b7559f7d969df38dedd8dd99011",
	"240a_scanner_image_targets.sql":                                         "15a429af918f8755bdd21c51c88e82b9635154ad7f05dab2d78e1afddb019716",
	"241a_scanner_typed_source_and_results.sql":                              "ffd95360d1dcb646c7ca502e8acfd0cd8326dcbd828a52a0d57ec69c8cc1826f",
	"241b_scanner_authority_epoch_backfill.sql":                              "8b18b691871e8ae4ff84cc6ad0695da4799af214021bd242610eb8fb1585d50d",
	"242a_scanner_role_attestation.sql":                                      "c45b3372706e7a7359b659404d78d742f26d3b72f2d212f1d1243033c94e4fbd",
	"243a_scanner_role_policy_install.sql":                                   "77686e57b16d5350445762c00075a4b8f690ede89c4684972406692e308d5c87",
	"244a_scanner_protected_capability.sql":                                  "ab3c6f6b0d112680ab616fb50eb5e90740d82a7fe46eaaf85bdb73e54983f2ed",
	"245a_scanner_scan_result_receipts.sql":                                  "a3a84597218b4d0e0852c714796f0cd0c8d40392bd9a0c2d058071e1257cdba8",
	"246a_scanner_source_collection_start.sql":                               "2b4ebff0778dc065416cc0a18a6b7358a2aa31346657543dc2980de09c8afc8e",
	"247a_scanner_source_stage_page.sql":                                     "24d030b6ba41376d52cc609b35ddcbeb53f9faa6297dada841e9961e35f5e4a1",
	"248_scanner_source_publish.sql":                                         "c98826fe410b6a704f566d518ae0d742913657554d3ee271fa554bd7b3bf6867",
	"249_scanner_existing_static_findings.sql":                               "cbb9e5c267d5eddd134d812ad2ac0d5cd6246d94353e849da1d9398ba64e5ee8",
	"250_scanner_attempt_authority.sql":                                      "9707a1e569ee3bda097fff91bb84f99e4848e2dde75b2df9bab378f2b2bd8d02",
	"251_scanner_discovery_cursors.sql":                                      "bc94a95b7111e1e36ef7bea11b19a2c2d41b055fcd97fa68fc3501ac51e76180",
	"252_scanner_discovery_cursor_api.sql":                                   "95b2a6f35204dce9631f2a18174d021644f9de3af9245c253a8575cdbe00444d",
	"253_scanner_canonical_admission_authority.sql":                          "19477b5f595922fd528f225656b89a3a065454b97f6d2909bb7d10f930851fbd",
	"254_scanner_public_advisory_policy.sql":                                 "d4c334d31748ee1e6913d7014ed30227c9c6629008626eeaf1ee872755abb749",
	"255_scanner_public_advisory_stage.sql":                                  "8bdf4c25957bfaf09d01fa06e731f819046c6ae2b066af68b59b3ebb98b1e1ac",
	"256_scanner_public_advisory_complete.sql":                               "5ee51348e4035eff59803d72ad75b73aecc9ab1784b735668dfeb0e6695f98d2",
	"257_scanner_public_advisory_publish.sql":                                "d66e08a63ec37bac288add989dd125095a980418221ad8bb7d2b0aae3cb0cdb4",
	"258_scanner_scan_fact_integrity.sql":                                    "aa3d0789f876cd9a399d288bd24fda6ed61a80ded199e4b7d96725b02e147c18",
	"259_scanner_advisory_epoch_guards.sql":                                  "93adb26124117e1b5a9c662de098b3e341866a1e79bea336023a9abe38bf98f7",
	"260_scanner_public_advisory_completion_guard.sql":                       "2a8a311bcdc73bb43f0877ccf061e106b6bdedbe9e27d35508a69513a4ce0aff",
	"261_scanner_advisory_producer_ingestion_acl.sql":                        "b0b538b32f73b62a3f17168da96d8db556168f03aebae1c205d98c59b9a5cc42",
	"262_scanner_static_identity_support_boundary.sql":                       "a0f7fa9dbbacb63e974078fa77c4aa2dddff5231f48266994d854bfef473cb95",
	"263_scanner_static_impact_public_authority.sql":                         "6b984535388f620b4dda0d951b9ddebb003d716de9ac63dadc91b5d20d3c040c",
	"264_scanner_static_impact_authorize.sql":                                "4d4fda0dc88145bc944b31b1915c6d6999c9092473870dc13f6d2f0f8321ef4a",
	"265_scanner_admission_authority_deny_no_row.sql":                        "24bb8591eda6c0176f39828758f371a50883accb43da54ef2ab9196102f5bdfb",
	"268_scanner_impact_publication.sql":                                     "cad0b5467813021771bb5240992367575da30d505b03e659631a876b1afbcb66",
	"269_scanner_impact_publish.sql":                                         "fdb2b822b4fdb88fac6f7b59477fe6cd72097f3a4de0622456d8ee11f66f0a0c",
	"270_generation_commit_fences.sql":                                       "3e202d1b460a962dfc0cf32f446bf5b893d409c67cfb6d34bf78e22c39a5c4d9",
	"271_owned_target_slot_progress.sql":                                     "370d0cd6ddb45855e2d62a1414f31fd0d94e6ac8fa0d5b7875791cb4b238b906",
	"272a_scanner_winners_dirty_capture.sql":                                 "f100c94e12c34adb8cf8e1749128df3fa5586758e93b14d7f8d6e1eddac54f18",
	"272_supply_chain_impact_winners_dirty_log.sql":                          "08869acd33a715f8d6c33dad16c2b1a18a7cbe1b9ac6532e85ff64b4e581617a",
	// #8875 lane 1: partial index serving the canonical terraform-backends
	// reader's backend_generations CTE (migration 273).
	"273_fact_records_terraform_backends_active_idx.sql":           "8ed310977b91f07644fbb3da43ecc268c902a6915a5314220ce034e284469442",
	"274_fact_records_os_package_source_purl_prefix_idx.sql":       "df4f6ee65c9d9b511cf787ef6ce181b33641ea8535de5651375a82303cd4b779",
	"243_vulnerability_source_state_packages.sql":                  "548ad5e4d9442064ba81026b49b7443590ae8244282aa138190d9c7182417438",
	"244_ecs_runtime_task_scope_index.sql":                         "04879797b6faf565ad46a774716ee9000c79358d082df1aa05b6ee8a760dace3",
	"245_shared_projection_intent_reopened_at.sql":                 "c00bc4a7c9953d3b84dbd03f241ec2c5adc1f9f5e97860cdf52586aa7d62e1da",
	"246_shared_projection_intents_domain_pending_age_idx.sql":     "936dfe6ad154a3f23bd3612ea6be75540f89ab4da20c2943630e4f1c62265a8d",
	"247_fact_records_manifest_dependency_folded_entity_index.sql": "35e560b560c16844220e34c4b5e0e16ed92d04dce0965ca6ffccb5719cccd5df",
	// #9971: per-instance NVD rolling cursor advanced in the generation
	// commit transaction (migration 275).
	"275_vulnerability_nvd_window_cursor.sql": "cd43d1ee51e8c722218a41a380177695c3ebdfb60ac166d69bcdc5550e7c9ddf",
	// #8875 round 2 S1: partial index serving the canonical
	// terraform-backends reader's outer leg (migration 276).
	"276_fact_records_terraform_backends_outer_leg_idx.sql": "c0bd4a5481aa15c474bbed70a12683af7c53dabcb0b242e38c88437422a9e3fa",
	// #9879: per-target refresh progress the coordinator paces configured
	// targets from (migration 277).
	"277_vulnerability_target_refresh_progress.sql": "7467eba5e1078d4ff6aa938a67f0ba9277879e98935966beed7b5a54b809ccef",
	// #9777 step 2: change-driven replan queue and commit watermark
	// (migration 278).
	"278_owned_target_replan.sql": "838e4b265eafa1f4799863f600d1cc726be5f57aed431b38b3dca300573a3af9",
	// #9975: fact_records autovacuum scale factors (migration 279; 276 is the
	// terraform-backends outer-leg index above).
	"279_fact_records_autovacuum_reloptions.sql": "abb875116a3a0447e14a97a2a1e418acf26f940631204a72273011be6326036b",
	// #10005: partial index serving the Crossplane SATISFIED_BY XRD read and
	// its derived delta-base read (migration 280; 279 went to main's #9975
	// autovacuum file on rebase, so this lane takes the next free slot).
	"280_fact_records_crossplane_xrd_entity_idx.sql":           "8d37a887df6a49dcabba4013617f49001c982414a497cac4a4b039fb130ea132",
	"281_fact_records_os_package_fleet_release_idx.sql":        "64cc468f370939da2a981299dc57d764300ec81a5d9833d5d586a64e1c3be5c7",
	"282_fact_records_os_package_fleet_release_source_idx.sql": "f4667eba816c0a57d05f4bcd48ca422c51bbb42543fa6f6f6cfee025a2a67fc2",
	// #10050: single-expression extended statistics on
	// (payload->>'cve_id') holding the CVE key probes on their partial
	// index (migration 283).
	"283_fact_records_vulnerability_cve_id_stats.sql":       "2d580fee981b0e73669decbe3e3a69b47866cd66a4259de2183ca7246f799a6c",
	"284_supply_chain_impact_scope_pass_state.sql":          "bd448553b0588e4190ecc0902f2b1028c97ebc3f4472a673de73417b006b2fec",
	"285_supply_chain_impact_scope_pass_state_contract.sql": "79b5cbf491b091ab0d7d1a471a757e1177d036dfd6347ac5dcdfee66928ccce4",
	// #10037: per-stream GHSA rolling-window cursor table (migration 286;
	// 284 went to the #10389 stuck-partial scope-pass-state file and 285 to
	// its contract comments, so this lane takes the next free slot).
	"286_vulnerability_ghsa_window_cursors.sql":     "d98f2bac99702585acd8c5ba08b52cf80ac9f6f0299fc394e59e6fd42ab1ad04",
	"287_supply_chain_impact_winners_group_key.sql": "30c69ca79a27cedfeeacaefa003a54cec2f0bf5d2631eda9e79578bd88b93936",
	// #10408: advisory and member-set arms of the holder fan-out lookup
	// (migrations 288-289) plus advisory-arm statistics (migration 290).
	"288_fact_records_supply_chain_impact_advisory_lookup_idx.sql": "8a73de804e3aa3be547d2365b7990d155994ca52bdfbf878e4d4b49fe940dbdd",
	"289_fact_records_supply_chain_impact_group_members_idx.sql":   "7fbde6adde73256852ecdbc539ee6e4c6f13f4b83b39967e09f3a58d999528ab",
	"290_fact_records_supply_chain_impact_advisory_id_stats.sql":   "d76663a5155ba8a6e996d7361114de61d5550ceb7924665525aad12598f49e1d",
	"291_fact_records_supply_chain_impact_winners_keyed_idx.sql":   "ac7f5a00ea7099e47ea55b6414a61ccee58ace8eb0d293841c1090bc89bf2454",
	// #10512: the generation index backing the retention intents probes.
	"292_shared_projection_intents_generation_idx.sql": "9a23375077009f8b661dee0cd706b6984e3b946fe02cf04826020afdad758f12",
	// #10544: retire the triple-only package-lookup index (migration 293).
	"293_drop_fact_records_supply_chain_impact_package_lookup_idx.sql": "e148e7c9305e9539fd2201c710d04945ca5d71ee5cf511bbab9af36e3e8c0972",
	// #10525: the generation index backing the retention work probes
	// (migration 294; 293 went to #10544, which rolled first).
	"294_fact_work_items_generation_idx.sql": "2ba56e7a4dec8240a10dff5dd06b3bda6871ec51463cc03526b875fbae1b89f6",
	// #10566: the synthetic advisory-groups scope seed (migration 295).
	"295_advisory_groups_synthetic_scope.sql": "f6f85c0171747797b524e0257d72581083f14b347779e7c8f49bbf8e4c073b72",
	// #10601 (reopened): the resweep-maintained collector-instance identity
	// column on the collector evidence summary (migration 296).
	"296_collector_evidence_summary_instance_id.sql": "c73898391b889bf378000a241cbf1aa8f692eb521f898586dc5a80a578600e88",
	// #10728: the per-run, per-year NVD baseline resume checkpoints,
	// separate from the window cursors (migration 297).
	"297_vulnerability_nvd_baseline_checkpoints.sql": "94bf3bf5917a7a928a99d8ab19b4edb336063b2b5836cc4a56e83d66f7dc2299",
	// #10768: the durable per-run NVD baseline trip latch, one guarded row
	// per run (migration 298).
	"298_vulnerability_nvd_baseline_trip_latches.sql": "9f86486081fd5d386d2cf2db6d3e5f5120392056089f271cd8da87be7f38650a",
	// #10767: the drained NVD-proxy dirty-row tally the baseline trip sampler
	// adds to the rows still queued, so it reads hourly inflow (migration 299).
	"299_supply_chain_impact_winners_dirty_tally.sql": "b4b4f1292871adaaafed765d0046e4cc56402280c7024212175dfe7695147701",
	// #10791: the open-items updated index serving the run-age bound
	// expiry candidate walk (migration 300; 299 went to #10767, which
	// rolled first; EXPLAIN pin tracked in #10802).
	"300_workflow_items_open_updated_idx.sql": "039ffd9df326c42133b4cbd1372301291fda0f208f2a79704342635f7df972b6",
	// #10809/#10810: the NVD baseline resume position (CVE ID half), seed
	// generation stamp, and chunk identity columns on the baseline checkpoints
	// (migration 301; 300 is #10791's open work-items index).
	"301_vulnerability_nvd_baseline_resume_position.sql": "f7b4d39baa6d460bd2dd33134082bd84dc99632c75dbe44be917f66e2d63aa92",
	// #10814: the NVD baseline pace streak column on the trip latch
	// (migration 302; 301 is #10809/#10810's resume position).
	"302_vulnerability_nvd_baseline_trip_latch_streak.sql": "d343e1f30665d584fcd3e0d72171095e71ec09e66c1e66e3d3f23583831c911d",
	// #10827 (R2: Global Key-Ordered Versioned Upsert): the dirty_version
	// column (303) plus the dedup of the append-only backlog (304), the two
	// partial unique indexes the writer upserts target (305 fact
	// five-tuple, 306 scope pair, one single-statement CONCURRENTLY build
	// each), and the key-ordered upsert replacements of the 272 (307) and
	// 272a (308, public-only) capture triggers. The function replacements
	// land after the indexes their ON CONFLICT clauses need.
	"303_supply_chain_impact_winners_dirty_version.sql":            "c60ff895244d5bb77ffff25d8fc5806a74d8f98e55a5524a2951d9ff95eca10d",
	"304_supply_chain_impact_winners_dirty_dedup.sql":              "497fd0a96766375e389353282f89b52aad1b8411d8ebdfb724380cfba02a5dd1",
	"305_supply_chain_impact_winners_dirty_log_fact_key_uniq.sql":  "3652f1574fe9427597bc87166f880746b0f71cf1ae0c5125705a6581353b4b1c",
	"306_supply_chain_impact_winners_dirty_log_scope_key_uniq.sql": "0ed47112a3fa22db2a746caa535312bbbcb1f0aa0ce54e5acf1851324f299250",
	"307_supply_chain_impact_winners_dirty_capture_upsert.sql":     "4c045b1366f782a783efebc4206b98e4564602bf0ee75ced6eb7ae3668583316",
	"308_supply_chain_impact_winners_scanner_capture_upsert.sql":   "4f8fc65e03c4344886e4e4fede0aabd5140208373dee57d1c2e8a0a29407610e",
	// #10837 direction C (hot-key coalescing): the shared staging queue
	// (309: table, sequence, non-unique seq index; no unique index on the
	// hot path) and the retarget of the 272 (310) and 272a (311,
	// public-only) capture triggers to plain staging INSERTs.
	"309_supply_chain_impact_winners_dirty_staging.sql":           "963ee79c83d78425336901d89f1de03af88eaf060a6eb541e692d5c0908c6aec",
	"310_supply_chain_impact_winners_staging_capture.sql":         "5a2c3a4ab72315528c184382a6d0937ce8f8facf6efcfb21e3c598c703d6d3f2",
	"311_supply_chain_impact_winners_scanner_staging_capture.sql": "5b5602347f33b713035f71cf99147ebd7c4f728b2c4abe7cbd15cdd025eae558",
	// #10828: the NVD baseline per-year plan row table (migration 312; 311
	// is #10837 direction C's scanner staging capture).
	"312_vulnerability_nvd_baseline_plans.sql": "940c733be9bddf69e1fd474c359e0513335671eb9d96e11af5cc2df171a3b8ab",
	// #10874: per-leaf autovacuum reloptions for the search index terms
	// leaves plus the documents table (migration 313).
	"313_search_index_terms_autovacuum_reloptions.sql": "4401f6cf97d36d4717217bd4e8f2397b740bc5ad551783bf475f6605eb5cffdb",
	// #10947: the durable COALESCE-once first-shortfall anchor for the
	// code-call CALLS shortfall park bound (migration 314).
	"314_shared_projection_intents_first_shortfall_at.sql": "5d978f63acf8e76e2df51fa0458fe87823c560a3f07a563b4ae2808623c53e42",
	// #10875: relationship lookup key v1 columns plus the
	// security_alert_reconciliation_keys sidecar (migration 315).
	"315_relationship_lookup_keys.sql": "578769fd865c5317351cfe33f7c4e25479af23a54d4bc2c91853e065eb28ca02",
	// #10876: the reducer waiting set-aside (waits_for kind+key, #10876;
	// renumbered 313 to 316 onto origin/main carrying #10874/#10947/#10875).
	"316_reducer_waiting_items.sql": "21cadebc4c4f8f27a6cce75e7caad4a7904702497507f31f60e0d13eeb0ce472",
	// #10878: the changed-evidence gate for the aws_cloud_runtime_drift
	// reopen (aws_drift_reopen_fingerprints, mirroring #8283's 193).
	"317_aws_drift_reopen_fingerprints.sql": "8ee6f519fcecd4e4545565f0ceb143376fda653eeca4f4d5fc08ecfd5b165042",
	// #10878: the changed-evidence gate for the container_image_identity
	// reopen (container_identity_reopen_epochs, same #8283 mirror).
	"318_container_identity_reopen_epochs.sql": "544baf1c36975f2425793f10b13c76be04d267e1fdb609e89a431b885afe8dbe",
	// #11021: the scope probe the 2e purge sweep needs for parked waits
	// of retired scopes.
	"319_reducer_waiting_items_scope_idx.sql": "fa91e1d7cf4e5b07585291a93fa2a555a6ce18a2489bf193eb12dc0464bdd87d",
	// #10878 follow-up: the audit clock (last_audit_at) for the
	// aws_drift_reopen_fingerprints gate; 317 shipped, so the column lands
	// here instead of amending it (#7002).
	"320_aws_drift_reopen_fingerprints_audit_clock.sql": "a2c25f09dcd452158528d4d56fe9066c47ec3677ae33dd16d64636da442b2cdd",
	// #10877: the workload/service-catalog reopen fingerprint tables for the
	// per-item read-set waits with late-arrival restart (renumbered 314
	// to 317 onto the #10876 base, then 317 to 319 onto the base
	// carrying #10878's 317/318).
	"321_corpus_narrow_fingerprints.sql": "503be2664ff2a0daf8f68c2f837c8fdedf18a581d33b5fb85d2fee9b8dc288b0",
	// #10879 phase 1: the reducer lease sidecar (fencing triple mirror with
	// fillfactor 70 and the conflict unique; backfill split into 323 per
	// #7961 -- table-locking DDL and bulk DML must not share a file;
	// renumbered 317/318 to 322/323: #11018 owns 317/318, #11021 owns
	// 319, the #10878 follow-up owns 320, #10877 owns 321).
	"322_fact_work_item_leases.sql":           "541cc6ff710aa9f7cdf694d0cf3036ee78f0d88f48e70179db4313eef349b99f",
	"323_fact_work_item_leases_backfill.sql":  "10f360f9d4c8af993a9d0472bafdea20ff0826bc006367648fb0cb0f35200709",
	"324_fact_work_item_leases_reconcile.sql": "358b2f8b50dc184d4df0ad7b6d5d0251c0ca6f12481c4cea76c8974cdd2afc5c",
	// #10671: the projector admission-wait counter on fact_work_items, so
	// admission-timeout failures retry against their own finite budget
	// instead of spending the shared projection attempt budget.
	"325_projector_admission_wait_attempts.sql": "3a344dcf8104515b5da51370e8d8f673b2a9f234a10127198bd4ccfae2587bd4",
	// #11081: deletes leftover lease rows under the claim-time liveness
	// definition; DML-only per #7961 (renumbered 325 to 326 at rebase:
	// #10671 owns 325).
	"326_fact_work_item_leases_11081_cleanup.sql": "579c907f963f394a8f67217ee3805004d51498bed65ba6a475fde6722edde7e2",
	// #11082: the drive-from-fact partial index for the code-import
	// ownership load (split first/cursor statements read it through a
	// MATERIALIZED CTE with no inner LIMIT).
	"327_fact_records_package_ownership_active_idx.sql": "7f23798ec875d3983501157e615829249eae25f7e518c5e25689e3d170bb40fa",
	// #11078: GHSA-proxy bucket column on the winners dirty tally (fact
	// rows whose advisory_id starts with GHSA-), read by the trip sampler
	// beside the ruled CVE-% rate (renumbered 325 to 328 at rebase:
	// #10671 owns 325).
	"328_supply_chain_impact_winners_dirty_tally_ghsa.sql": "203127370c2c10a206df811af13aa54e4d401ba27875bc2554b11e69aa6f96f3",
	"329_supply_chain_impact_winners_contract.sql":         "d07f9b9aeac4f0583ce3f650d984ffb4448618ab9178d76a5f029764caeca437",
	// #11129: captured_at btree on the winners staging queue so the
	// residual minimum is an index endpoint, not a whole-queue scan.
	"330_supply_chain_impact_winners_dirty_staging_captured_at_idx.sql": "28490c761bb6b63434516415ed1632359d9e403a4a3ce694fa851ad691acb6f0",
	// canonical winners read model (renumbered 325 to 331 at rebase:
	// main owns 325-330).
	"331_supply_chain_impact_winners_payload.sql": "c3179cbcf63f56d81c7fc9eef4872148d4fe4a8671b66c5b10d076c979cea5bb",
	// #10880 slice 1 follow-up: idempotent backfill of the 331
	// columns for pre-existing winner rows, split per #7961
	// (renumbered 326 to 332 at rebase: main owns 325-330).
	"332_supply_chain_impact_winners_payload_backfill.sql": "0d40beb25d23cfe156292977048d2b50cb5c5bd173974a13c6f7a2e9aa187660",
	"333_projector_source_paced_waits.sql":                 "a515c9de888c429b2d5f855d710d80c972929573f383d5548dab74aa30b3a9bb",
	// #11182: the projector replay baseline on fact_work_items, so a
	// replayed row gets a new row's projection retries without resetting
	// the attempt_count claim fence, plus its two audit columns on
	// fact_replay_events (numbered 334: 333 is held by the #10882 lane).
	"334_fact_work_items_replay_attempt_baseline.sql": "01b34d1e47815656588a5e6aa5159a53cf7c0ec526ba3135c85d1174cf5ad735",
	// #11131 adds the staged winners audit sweep cursor table (renumbered 331 to 335 at rebase: main owns 331-332 and 334; 333 held by an unpushed lane).
	"335_supply_chain_impact_winners_audit_sweep.sql": "f142f55f705b74f370d0515a51ea5c5768d5e088278722c201a91453a0400ea6",
	// #10643 PR 2: the foreign-member token function v4 and its
	// concurrent GIN index for the key-range holder read's member arm
	// (numbered 336/337, the next free numbers after main's 333-335).
	// 336 was re-pinned before release when the review's F1 finding added
	// the 1,024-byte token bound (arbiter ruling 10643m); neither file had
	// shipped.
	"336_eshu_sci_foreign_member_tokens_v4.sql":             "0e9bd61512fbaa996b3b14794029bc629f5b77acc0ce81e527feb4d3230fcb58",
	"337_fact_records_sci_foreign_member_tokens_v4_idx.sql": "7dfba4e2f18c8c4a24b591eba32be31d938ebd6af415055e79ba65f830f370c3",
	// #10880 PR-B1: the per-support table behind the grant-scoped reads
	// (numbered 338: 333 to 337 are main's).
	"338_supply_chain_impact_finding_supports.sql": "9355b094248c1efc43b060e499f5931ae9bdd3932fcbba20fbac996faf79f5e6",
	// #11197 (#10880 PR-B2b): the four holder-read indexes on the per-support
	// table, one concurrent build per file (339 to 342; 338 is B1's).
	"339_supply_chain_impact_finding_supports_cve_idx.sql":      "17697db84b367777ac82492ed39f4fd6e4798af724360f46301ad3943f0910ef",
	"340_supply_chain_impact_finding_supports_advisory_idx.sql": "2aadef166920a1007eeb9ead0cbccbe86e12cd3fc34a07ce61131b3027be25a4",
	"341_supply_chain_impact_finding_supports_members_idx.sql":  "960548b128b05ad95009391eb0858fe8b7fb74ce263de80a884f56be77892f82",
	"342_supply_chain_impact_finding_supports_tokens_idx.sql":   "e4975ba8ff73fab990820a0403a449609d25a31270a2be02d7a7736b83269265",
	// #10880 PR-B2a: the two partial indexes behind the unscoped existence-filter
	// reads (numbered 343 and 344; 339 to 342 are reserved for PR-B2b).
	"343_supply_chain_impact_finding_supports_precise_key_ordered_idx.sql": "26542615642bf2df191537b44df8a539e7d2b0db158fe8e53e6fcf83f9a0af2d",
	"344_supply_chain_impact_finding_supports_image_ref_idx.sql":           "66f8c261f923edcd0ee8988beeab6406f92bbed90ac21fb7c674ced430c3c21f",
	// #10880 PR-B2c: the partial package_id btree behind the package arm of the
	// supports read (numbered 345: 339 to 342 are PR-B2b's, 343 and 344 PR-B2a's).
	"345_supply_chain_impact_supports_package_idx.sql": "0361ead01bbf98ea17f66fe54f77bd5984d6726ba81bf78bef84787f2b811d6e",
	// #10880 PR-B2c: the partial (repository_id, fact_id) btree behind the repository
	// arm of the supports reads (numbered 346 beside 345).
	"346_supply_chain_impact_supports_repository_fact_idx.sql":            "6e4de5e73cb32e932cd7b7b7ce7ad63063f2f8684f590bdc33ebd4975dafc484",
	"347_fact_records_vuln_pkg_eco_scope_gen_active_idx.sql":              "8b8699d0e2ee0154c9705498bc42012099f2a6010ffde4fb107277e5d0640814",
	"348_supply_chain_impact_finding_supports_backfill_verify_cursor.sql": "b329d635afe998a087c2faef1295156935583d95b5002b6ca7b3328e0e2d8edf",
	"349_fact_records_vuln_pkg_eco_stats.sql":                             "9b739659bcd23e5efb2cb390b4722ca16ced88c04878ef18e5bf9dbf54756d26",
	// #10880 PR-C1 a: the nullable stable_fact_key the upsert fills outside its
	// write-on-change guard (349 is #11376's eco stats on main).
	"350_supply_chain_impact_finding_supports_stable_fact_key.sql": "ccc38b897b2e04bfed6fc0df1401d55e43a8e765da3cd1f4945a8030d83d62a1",
	// #10880 PR-C1 c: the retracted-keys table the recovery reads take over from
	// tombstoned fact rows.
	// #10880 PR-C1 e: the winners dirty-capture functions that read finding facts
	// now read the supports table (352 the scope delete, 353 the scanner pair).
	// #10880 PR-C1 g: the keyed probe index on the supports table.
	"354_supply_chain_impact_supports_keyed_probe_idx.sql":                 "4246408e80e74397f912c3af7d32f6300d4882431e45d2e2809c1f03dbb5c80f",
	"352_supply_chain_impact_winners_supports_scope_capture.sql":           "f23383da86bfe3a234aa6b07bb10ad9c63c0475230aae46ac963121b4e242ba6",
	"353_supply_chain_impact_winners_supports_scanner_capture.sql":         "4b4237a659e753e35d4e13b6d1b2c813a4d96c548598ef7ffa8676d307b26549",
	"351_supply_chain_impact_retracted_finding_keys.sql":                   "0c8e4ff4a9553cb5502bfe3c32309b4ff642598c998ed650572cc1bbdcf95231",
	"355_supply_chain_impact_winners_scope_capture_facts_and_supports.sql": "4c26b6ad8070147fa1eeb75dabe68fd7e0ae1613bbf34313b7458f17aa44b642",
	// #10972: the stored-side identifier index for the staged-audit
	// single-scan range (renumbered 350 to 356; 350-355 taken on main).
	"356_supply_chain_impact_winners_canonical_ident_idx.sql": "b9da75613d73e4b1b6a06e33024a78f0859b2e7f894cb6400a745f13c68b5195",
	"357_supply_chain_impact_finding_first_seen.sql":          "0a2cec32763684bcda023bec7f303da445ac46c506b9bd6b7569946fc2575064",
	// #10880 PR-C2 k: the reject trigger on fact_records for the finding kind
	// (numbered 358: main took 357 for the first-seen stamp).
	"358_supply_chain_impact_finding_fact_write_stop.sql": "3e0df69f6781648750b9eb881bbccb94f3df79245ba92e042a84845935f8195f",
	// #11466: the durable set-once-per-value enrichment first-carry stamp
	// table backing per-source enrichment-arrival-to-rescore measurement
	// (numbered 359: 358 is held by the open #11476 write-stop lane).
	"359_supply_chain_impact_winners_enrichment_first_carry.sql": "06e993aa8a94dc6ba64e8969e5cde0b2951f0386b409fb451516d612a140c431",
	// #7584: the partial trigram GIN serving the targeted anchor-scoped
	// relationship fact load's lower(payload::text) LIKE ANY predicate.
	"360_fact_records_anchor_payload_trgm_idx.sql": "4db8040b3d0b7d4875fc10cfa0a939a9868434e938c089fd3273377715b082d7",
	// #11613 PR1: the holder freshness watermark columns on the per-scope
	// pass state (watermark token, generation, evidence-complete flag).
	"361_supply_chain_impact_scope_pass_state_watermark.sql": "6db4c87496892550ae5befe11c9757df3a826d91d6900b52550c3638675e45fe",
	// #9975 round 6: the key_presence bitmask column on the supports table.
	"362_supply_chain_impact_supports_key_presence.sql": "401269fc49a983b3837dc5f7b0af63771596b888254bf9902babc9d441793da3",
	// #9975 round 6: the covering btree for the triple-guarded keyed probe.
	"363_supply_chain_impact_supports_keyed_triple_guard_idx.sql": "87dbb73e86d06329adf40b922c24cec02bf610b0ea246ce0c4e501dd4347fd15",
	"364_fact_work_items_last_requeue_reason.sql":                 "b1a4d7481a435ff6978056c784313876c99fb1bc98d7456c080d2f1800bad365",
	"365_cross_scope_ack_trigger_requeue_reason.sql":              "276688b78c6dc43b469c4fa7b8bf5f625a074a94fa75cb7eeab1ca2f870f18b9",
	// #11120 lane A: the covering winner btree for the TOP-1-per-key keyed
	// probe (identifier prefix plus the complete ranking order as key
	// columns), built CONCURRENTLY.
	"366_supply_chain_impact_supports_covering_winner_idx.sql": "c5798020894edf272bb978fbdc97d372b1e7d2c4a9184144f4864bb1a604b717",
	// #11715: the typed extension_hosted and scan interval projection of
	// collector_instances.configuration plus its fail-closed freshness flag.
	"367_collector_instances_projection.sql": "e312d2df235da5fe529fa2214795d7ddb99017e962e6f840839028c571911478",
	// #11715: reconcile_public_advisories_v1 replaced in place to store the
	// Go-derived projection on public-advisory-owned collector_instances rows.
	"368_scanner_public_advisory_projection.sql": "1eef06cce55ccc27b90d17d2df9d21a09224af08df4b29043c84127cab7bf879",
	// #11728: the durable owed set of the bounded maintenance reopen wave.
	"369_deferred_maintenance_reopen_owed.sql": "ff550b5e18f301de641a9365881134aff1f409aaca382d9ce2d96a0993c5e8ab",
	// #11370: the plain canonical-key btree behind the identity-first explain.
	"370_supply_chain_impact_finding_supports_canonical_key_idx.sql": "9ab1fdd40b99971565a51dac9aad076f089102cb65833940f55152abec5aae5f",
	// #11119: the bounded full winners sweep row and its recorded scope-mark
	// set.
	"371_supply_chain_impact_winners_full_sweep.sql": "bf1afc25e52c850e2804883163d5cbcb2ef4a5e254725358d57a23bb8ca0ac93",
	// #11800: the WHEN clause that scopes the public advisory completion
	// guard to the transitions its function acts on.
	"372_scanner_public_advisory_completion_guard_when.sql": "04bb8167c4f4d1fb592bfcfff9d918800d017bda5dcedc2f5ad20b41ae263480",
	// #11743: partial expression index on sbom.component CPE 2.3 (part:vendor:product) keys.
	"374_fact_records_sbom_component_cpe_product_idx.sql": "5ba6447b9dbdc68ce4038c1167fe2efd4f4d0c436b8489ad75e2d48bb25ef8a4",
	// #11492: precomputed advisory catalog rollup read model, reverse scope
	// index, singleton state (with sweep_id fencing), append-only dirty-scope
	// queue, and triggers.
	"375_advisory_catalog_rollup.sql": "708f35c2f32cdf39110b99e0c4f004ad862e1ae7ebf4a5d841b906c7fc64f411",
	// #11492: partial expression indexes on fact_records serving incremental
	// advisory_catalog_rollup recomputation and GHSA 1-hop norm expansion.
	"376_fact_records_vuln_advisory_key_active_idx.sql": "09e867e0c02183214e495cc192e01b7758d0584f5ccb91afaf7e42a06ffa1e79",
	"377_fact_records_vuln_ghsa_norm_active_idx.sql":    "1a00c23cf42f6538caaf97aa5b2eed2b4ecf1cd966bcebe30d5a0b4a7d6df775",
	// #11512: partial claimable-source btree on fact_work_items backing
	// per-source reducer backpressure consults, built CONCURRENTLY.
	"378_fact_work_items_reducer_claimable_source_idx.sql": "722f641801f851218e94126e55e0db0548028b5320a4127cddc0207792451b46",
	// #11905 (Refs #11867, #11120): retire the redundant 363 triple-guard
	// index concurrently so TOP-1, full-sweep, and key-presence probes stay
	// on covering_winner_idx (migration 366).
	"379_drop_supply_chain_impact_supports_keyed_triple_guard_idx.sql": "23efd4f229a23afd22df70f0e34aa6aff9b4214d2c219e1afe6cd44778bf3cca",
	// #10643: covering (cve_id/advisory_id, scope_id, generation_id) partial
	// btrees serving the WITH RECURSIVE loose index scan holder reads, built
	// CONCURRENTLY.
	"380_supply_chain_impact_finding_supports_cve_scope_gen_idx.sql":      "7297bdaf7d9c6c77457e582e6ced5a921868463bf0d65629d963e8acc5edfb37",
	"381_supply_chain_impact_finding_supports_advisory_scope_gen_idx.sql": "e70ec08956508438f324bd6c093eda952d5a47f39905aa2a53916c901ff5bb05",
	// #11920: semantic no-op hash and targeted cross-scope completion columns
	// (metadata-only ADD COLUMN with fail-open defaults).
	"382_cross_scope_completion_semantic_targeting.sql": "2d8fca4ea4dbc137cf0eba5d3ead364de78fa200b848e4dfcee1da003efd51fe",
	// #11940: hash-sharded canonical winners maintainer (16 independent shards):
	// deterministic 5-tuple hash function, shard_id columns on staging/dirty_log/
	// materialization, per-shard indexes, guarded scope-key unique redefinition,
	// and supports/scanner capture updates.
	"383_supply_chain_impact_winners_sharding.sql":                            "9730d05e6383eead5d28287a4fee5b5f08ef2043808d8fab24984d76a34cb03e",
	"384_supply_chain_impact_winners_scanner_sharding_capture.sql":            "e895c812042e93348c3be0c33d368e9da13d04567b76ca13183ad60cef853f10",
	"385_supply_chain_impact_winners_dirty_staging_shard_seq_idx.sql":         "ad50dcb4876d9d77a401b1227692ba7e155a87c939404ac1be38b5724fc1c071",
	"386_supply_chain_impact_winners_dirty_staging_shard_captured_at_idx.sql": "21289297d251f9bda3cc92133469fd415267c5868aec401f812189f3565d6486",
	"387_supply_chain_impact_winners_dirty_staging_scope_seq_idx.sql":         "55bd0cbe739b1ebc5746b7a44eb7aebb71e62c395c67cb87b5101d9d81efae0d",
	"388_supply_chain_impact_winners_dirty_log_shard_captured_seq_idx.sql":    "d06d070c34f0d27a18e3578eba805931eee338801a4388a64e33063842ea84bd",
	"389_supply_chain_impact_winners_dirty_log_scope_shard_uniq_drop.sql":     "e312f3711cba97371c98296ecda78c7c22a272d864d25a7fd6cbdf7d4f3e3e3e",
	"390_supply_chain_impact_winners_dirty_log_scope_shard_uniq.sql":          "5df5c1774f85b43f2daefb0e9529de3bdb02f4a2c04f8bea75be7dc6729ba96d",
	// #11937: retire nine verified zero-scan legacy/post-358 fact_records
	// indexes concurrently.
	"391_drop_fact_records_active_container_image_refs_idx.sql":           "c925e69a8dc70585e56ab4b028a3906323f5ef21667c89aad81b4bd6f2a52268",
	"392_drop_fact_records_supply_chain_impact_lookup_idx.sql":            "c124e716bdf3f2aee6f64fbb1b0d20cf7ac0f686ae9065c339638f6e655e8a85",
	"393_drop_fact_records_supply_chain_impact_status_lookup_idx.sql":     "af86311ab6bbbc6f2f9622ada97f3587de8fc9269ef22bbeb8dd4488aed2ccbd",
	"394_drop_fact_records_supply_chain_impact_priority_lookup_idx.sql":   "802446dc161ee1e69376056175866370745abb1649a22f1e1f95a11e624a781d",
	"395_drop_fact_records_supply_chain_impact_repository_lookup_idx.sql": "f915874a8b78ebbb137786a54d8161470f0e8f313ae99814b74f7baa6bd342ec",
	"396_drop_fact_records_supply_chain_impact_finding_id_idx.sql":        "9f012751e6eb3ea51d36c170f8b7797c99acc667ef50918062eecef1feb20926",
	"397_drop_fact_records_supply_chain_impact_advisory_lookup_idx.sql":   "418aa61a2b54d54bd65762d2ab7c0470507c90d596b1c5d2cf298c08c78fa16e",
	"398_drop_fact_records_supply_chain_impact_group_members_idx.sql":     "8ed8008f6db803c2ad40471bc6210ec64e9755848ecfe7a6cfa4c7e39b8afd4e",
	"399_drop_fact_records_sci_foreign_member_tokens_v4_idx.sql":          "4551e8dcec54547edfa7b5dfe7926c7e409f9f456029b4ec8d52710f1bd1cb5f",
	// #11937 Part 2: trigger-driven changed_since_* scope-delete cleanup +
	// one-shot orphan cleanup (separated per #7961 lock-shape gate).
	"400_changed_since_scope_delete_cleanup.sql": "2821370a0b2492050c26327852df02ae979d88d921503bfec7edf114821c68bb",
	"401_changed_since_orphan_cleanup.sql":       "801aa8c8ed20e0310daf1bccf16dc9cb0b59095e4445fac3499a1f31e7870198",
	// #11937: per-generation retention row count cache + atomic delete cleanup trigger.
	"402_generation_retention_row_count_cache.sql":                 "a5475484963239553adecd95dda7bae8cf6dd4cc2a15c31a6e56b605c0b4dc90",
	"403_generation_retention_row_count_cache_cleanup_trigger.sql": "a2aa9eb1dc9e580f3a2429a77b865cd06eedba383ca4116d2a17c9ed379fd10c",
	// #11938: nullable committed_lsn pg_lsn on scope_generations for LSN-fenced
	// standby read routing.
	"404_scope_generations_committed_lsn.sql": "1a83c35ede479740cb3637013ca87dcc959c86f4d2b07523d1edb00030d53dfa",
	// #12011: kind-partial covering index on (scope_id, generation_id,
	// fact_kind, fact_id) for repository_scope under custom and generic plans.
	"405_fact_records_supply_chain_impact_repo_scope_probe_idx.sql": "1723c471c398fc03757721320317cbf3a2353334ef66937ff68d9583a50954be",
	// #12010: disable fastupdate on fact_records_anchor_payload_trgm_idx so
	// pending-list TOAST storms cannot accumulate on trigram lookups.
	"406_fact_records_anchor_payload_trgm_fastupdate_off.sql": "ceca9fc776e1776475184b2f3b7d88ccd5ebc8170d70d15d00d0058f5a39b3aa",
	// #11942: per-(scope_id, generation_id) index of ArgoCD manifest bearing
	// and generator config presence plus its (generation_id, scope_id) cascade index.
	"407_argocd_manifest_scope_index.sql": "1655042936572c08774398e957b8da5a554642ada5f174acf278f710f8f85e1f",
	// #11943 Stage 1: catalog-only owner_scope_id columns on supports/winners,
	// coalesced asset dirty-trigger table, and concurrent partial owner_scope_id
	// and empty-owner legacy fallback indexes.
	"408_supply_chain_impact_finding_supports_owner_scope_col.sql":   "b4cf46a995f83cde428e9c8c134ab274d08eab3b6cfb12cdf351bfa811af278c",
	"409_supply_chain_impact_canonical_winners_owner_scope_col.sql":  "efbd1ccfdedb102fca526937159ae4b08f30894f232868ac0f587b40c353a6b3",
	"410_supply_chain_impact_asset_dirty_triggers.sql":               "4547a5205ea532714d33501c490f3472b7916aa1f627fddc7c699937ea13ba83",
	"411_supply_chain_impact_finding_supports_owner_scope_idx.sql":   "958f0266fd20a618d2adce4b017e073ca5b61dc83def1d9433f6421517fa3558",
	"412_supply_chain_impact_finding_supports_legacy_scope_idx.sql":  "3942ab22c54bacaa170a7fa6165ab8490cf4eed3278d69fdb1275c53506fd8e1",
	"413_supply_chain_impact_canonical_winners_owner_scope_idx.sql":  "c579084df17a97e731b59161477df7891f85915f3c702c886cf5083f6e3f948f",
	"414_supply_chain_impact_canonical_winners_legacy_scope_idx.sql": "b768a1d43fc20b53023269c9f6ca781edf0e86dbe8a1ad37b93ceefd58b88b6b",
	// #11941: materialized domain_readiness_gates table + deterministic triggers
	// on graph_projection_phase_state (415, DDL only) and idempotent backfill
	// (416, DML only per #7961).
	"415_domain_readiness_gates.sql":          "d154bcc45c4e5bd45f131e9b13fef00ee12223f794dc20f625a37334d0776eb1",
	"416_domain_readiness_gates_backfill.sql": "24d19fea205970e5934501cf6d9b5f89532422fe920b4880755a07f7714c6ba4",
	// #12029: partial index on fact_records (scope_id, observed_at DESC,
	// fact_id DESC) WHERE fact_kind = 'terraform_state_warning', built
	// CONCURRENTLY to serve terraformStateRecentWarningsQuery without scanning
	// fact_records_scope_generation_idx across all historical generations.
	"417_fact_records_terraform_state_warning_idx.sql": "df7b4d2931190e1305e514a0858726042bb43fb70fc181ef1873ed031a3a0266",
	// #12031: concurrent covering partial index on (scope_id, generation_id,
	// observed_at) for the container-image-identity epoch probe.
	"418_fact_records_identity_epoch_scope_gen_idx.sql": "12c599b9ef4988f36b81c2c5f507f43c26b7d294ad7bfda5b53ff9a7d82ab9a0",
	// #11943 Stage 2A: claim lease columns on supply_chain_impact_asset_dirty_triggers
	// (419, DDL only) and concurrent claim/lease-takeover index (420).
	"419_supply_chain_impact_asset_dirty_triggers_claim.sql":     "78840dd43c90780ad732c1e625028ba9a82837eaf09cced5062a5dee128b7e65",
	"420_supply_chain_impact_asset_dirty_triggers_claim_idx.sql": "735fa7f15d53d3ec64567b87dc005369fb9f5fdab745f700647f3f209f4ae5d0",
	// #12019: relationship_reference_candidate_keys backfill ready marker
	// table (421) plus concurrent partial pre-v2 (422) and v2
	// unconditional-markers covering (423) indexes.
	"421_relationship_reference_candidate_keys_backfill_markers.sql":          "b90259f177de156ea93ce93b7e05cfbe49b216ed7b5f571786de8cd928971f20",
	"422_relationship_reference_candidate_keys_v0_idx.sql":                    "ff76f3a4f41b57f2c52d9508fe7590107ddafc98744c418f485a57fffb3f57d5",
	"423_relationship_reference_candidate_keys_unconditional_markers_idx.sql": "8a062ce56465e70887085aa4101ac02a4bb9c70ea6ae0c083ebc9bcdd5564584",
	// #12151: anchor container_image_identity_current_support_facts_for to
	// existing container_image_identity_supports indexes via per-scope UNION
	// arms with early LIMIT stop, and short-circuit legacy_candidates via an
	// InitPlan EXISTS probe when no active legacy rows exist.
	"424_container_image_identity_current_support_facts_index_anchored.sql": "04b5e478974c1093d9a3705c4c009344a7b3ea04174424bad620dfd9c1509ad3",
	// #12152: concurrent partial btree on container_image_identity_scope_state
	// (last_set_id, scope_id) WHERE last_set_id IS NOT NULL so unreferenced
	// support-set GC anti-joins probe last_set_id via index without seq scans.
	"425_container_image_identity_scope_state_last_set_idx.sql": "f357770f347e3edc521454b714f6e92626b821d9c3561a28104f38f3b396d5a0",
	// #12104: widen advisory_catalog_rollup dirty-scope capture functions so
	// non-canonical scope kinds carrying vulnerability.{cve,affected_package,
	// known_exploited} facts or existing rollup membership mark dirty on
	// activation, rotation, retirement, and deletion.
	"426_advisory_catalog_rollup_fact_kind_capture.sql": "89b19617e098fb7c618c0eaa05f41bfda13cb48e0c59ee898c7895d99efbf569",
	// #12160: concurrent partial btree on supply_chain_impact_finding_supports
	// (subject_digest) WHERE subject_digest <> '' backing the hidden-by-grant
	// completeness probe for digest-keyed Kubernetes environment rows.
	"427_supply_chain_impact_finding_supports_subject_digest_idx.sql": "712b9e49e862a88efc399029889fa36cc05296fb805ab8089ba367fa895500aa",
	// #12160: concurrent partial btree on fact_records
	// (BTRIM(payload->>'cluster_id'), BTRIM(payload->>'namespace'), observed_at
	// DESC, fact_id DESC) WHERE fact_kind = 'kubernetes_live.namespace' AND
	// is_tombstone = FALSE backing digest-bounded runtime-context lookups.
	"428_fact_records_kubernetes_live_namespace_lookup_idx.sql": "3f0e38f367c83af92313a5dd3a7c9d45d3e4895e81845613b7f215f2486ce845",
	// #11943 Stage 2B-1: normalized catalog index tables + backfill state (429),
	// active asset key index tables referencing ingestion_scopes ON DELETE CASCADE
	// (430), and concurrent partial winners (cve_id, owner_scope_id) index (431).
	"429_vuln_catalog_index_tables.sql":                                      "23ff4e55adb6754fee6b175bd1a7f4703cef37473ec0cb1cd24386eb727606f1",
	"430_asset_key_index_tables.sql":                                         "882acba1a321fe3761666ff17e454ce166f590b0dfdffd02e3e44eea6f92e9fb",
	"431_supply_chain_impact_winners_cve_owner_idx.sql":                      "10eb499b172a8a2cf954b218eb77557c5801371a89c78e449b96243aa6009e67",
	"432_supply_chain_impact_asset_dirty_triggers_stage2b1_backfill_idx.sql": "53f22301e97b820cffd401d0937a39e36c9b17e7da825efaa9d4d2946e489484",
	"433_fact_work_items_supply_chain_stage2b1_backfill_active_idx.sql":      "c5164d70b44cc33d7c511fc60540d465eabc0b73786895a1dcbbca37edfd3687",
	"434_config_state_drift_repo_reopen_fingerprints.sql":                    "9980dafad94d33d6d7ed41dad81d7c2dc0eedc9a1a6fde40997599d7dde47193",
	// #11937 Part 1B: retire six verified zero-scan non-unique fact_records
	// indexes concurrently (438 uses the full 66-byte DDL identifier matching 003a).
	"435_drop_fact_records_active_package_dependency_entity_idx.sql":                  "8e5829a487be030dce72980ddc05814555a4e99c8b310bdb047574bad8ef72b9",
	"436_drop_fact_records_work_item_external_link_url_idx.sql":                       "b67d3fd565312b09cf3d42f94050fbe1b05eda61f86a70ca0be8d5d87f903080",
	"437_drop_fact_records_container_image_identity_service_anchor_idx.sql":           "9464861716c4e2d663f58df262b877adcb17a041174884d86e712f032d784f3b",
	"438_drop_fact_records_container_image_identity_source_repository_anchor_idx.sql": "f908ad03d913ee32ba61b49fa6b74ce92b1bcee0f2ac12e4bb39b01cc26658de",
	"439_drop_fact_records_container_image_identity_workload_anchor_idx.sql":          "dd80e135c7dca0cd6fc2235291b63435fd42e65425067a934abf184c38adf16c",
	"440_drop_fact_records_container_image_identity_repository_idx.sql":               "b6335428d778efc71046293d3f92b1c13f1433c70d9a00e6082431d8d4252101",
	"441_fact_records_terraform_state_resource_multicloud_identity_idx.sql":           "14dc495940771fe82d17660f9004137bc5cde3d34e5aef9279eb33d4226b5502",
	// #12221: partial ECS tfstate service name index (442), immutable AWS
	// resource target key extractor function (443), partial GIN index (444),
	// and partial AWS sibling scope (account_id, region) index (445).
	"442_fact_records_terraform_state_ecs_service_name_idx.sql": "a393ea4e41b800e76893d4a62c4ca67f8f6025f2123ba20ef9f75acb7648eb91",
	"443_eshu_aws_resource_target_keys_v1.sql":                  "98351e753dc1523507636fd1417e3fd76a88fe9007b366a26914ffa939fe64f8",
	"444_fact_records_aws_resource_target_keys_v1_idx.sql":      "1e8357cfa6ab92c0cf8c51bb2520e0db57e2a3d2ee62cc18507069459d6309fe",
	"445_ingestion_scopes_aws_account_region_idx.sql":           "8e3875b4851a2729379953a21a3f9c59db4e9f106529894e5f84ee5769e99b1e",
	"446_workflow_runs_vuln_intel_latest_idx.sql":               "a66735621270d60f4b0aaf95c9cc55755c8684d888f56f5ce772cc57b765043d",
	// #12223: concurrent partial trigram GIN index on graph_node_owner for bounded
	// cloud resource `q` search.
	"447_cloud_resource_owner_search_trgm_idx.sql": "a1be8699028dbaf0771222733c39cf5066366aa27e107281d9a8a446f0fe3a82",
	// #12224: multi-cloud DNS records current-generation read model (448)
	// and widened cross-scope completion consumer lookup index (449-450).
	"448_dns_records_current.sql":                            "02db28185cd998e33b7c4e5b5199fb96411763b4b8faed6de509d04e831e44d7",
	"449_fact_work_items_cross_scope_source_v3_idx.sql":      "3e086340663cdbd6e74466e584aafe05debd762852adfa72c2c2c825802b28b5",
	"450_drop_fact_work_items_cross_scope_source_v2_idx.sql": "2606cc102d4fd28ca2b355e25ccad04b8ca84f8448d6e80519a13124b8d96e94",
	// #12313: concurrent composite B-tree index on supply_chain_impact_canonical_winners
	// for (repository_id, severity_bucket, priority_score DESC, finding_id).
	"451_supply_chain_impact_winners_repo_severity_priority_idx.sql": "086539ff64a8d2520c8845a90b7aa5d30551775d49711f9726e4acc206dcf6e7",
	// Migration 452 (#12225) adds terraform_provider_declarations and
	// terraform_module_declarations.
	"452_terraform_catalog_declarations.sql": "c74701f053c6a9c459e68da3149f9d8a9db72d25a78cf9fa0d74b9d171ce5fa1",
	// #12308: concurrent partial B-tree index on content_entities for deployment
	// configuration entities (renumbered 451 -> 452 -> 453 at rebase: #12313 owns 451, #12225 owns 452).
	"453_content_entities_config_kind_partial_idx.sql": "d38002c41230732f41d74e8de8b4627da5e31b06ad011f2fb35628755667d753",
	// #12307: immutable tfstate anchor-key extractor function (454), partial GIN
	// anchor-key index (455), partial managed-type index (456), and partial
	// tag-observation keyset index (457).
	"454_eshu_tfstate_resource_anchor_keys_v1.sql":             "149cdaf6a41f6ce4230f819f7ea88884d47e3a75991092b4c3f263d52758b21e",
	"455_fact_records_tfstate_resource_anchor_keys_v1_idx.sql": "4291a7781153ca660c9a31606830749e492f29faf4af540beca18fd1f65a0107",
	"456_fact_records_terraform_state_managed_type_idx.sql":    "7da2636aa4b2c645e126588226c09a64eba936ca82c7c9e23132c77625733051",
	"457_fact_records_tfstate_tag_observation_keyset_idx.sql":  "6b8827dba86b1dc19ece337e08889131a848ce92caa2b7256a40a808e83a786d",
	// Migrations 458-459 (#12310): concurrent partial btree indexes on
	// fact_records for active SSM host application name/prefix and instance_id lookups.
	"458_fact_records_aws_ssm_host_app_name_lookup_idx.sql": "dc99b3aabc31d040c73da60b1f4561bed1bd5aefde044f934582ee6c5ba5d5ba",
	"459_fact_records_aws_ssm_host_instance_lookup_idx.sql": "f23c5525e893a46eacf080244c0d3bfae4af28e285f3b9beb9177fabb3f44ab1",
	// Migration 460 (#12222, PRRT_kwDOSU-uHM7AximS) adds the concurrent
	// scope-leading keyset index dns_records_current_scope_keyset_idx.
	"460_dns_records_current_scope_keyset_idx.sql": "9b2096c79ae14c037f4fa2c64ec95981ffc1274712aa6807d6f48fd3f84b801c",
	// #12310 round 2: instance-leading partial expression index on
	// fact_records serving the cross-scope SSM host instance read
	// (ListSSMHostFactEnvelopes); complements kind-leading 459 for
	// instance_id-first predicates (renumbered 458 -> 460 at first rebase,
	// then 460 -> 461: main's #12222 owns 460).
	"461_fact_records_ssm_host_instance_idx.sql": "0d6bd3bea6388d04b01377ede58f43b504961a257afaee442ec75270e8097a91",
	// #12303: widen dns_records_current.provider CHECK constraint to allow cloudflare (462).
	"462_dns_records_current_cloudflare_provider.sql": "b9f6a090f0d08506e8c5219af76404d29fbc9dd01d0b66e2f7185a58c7bd87c6",
	// #12303: widen completion consumer index (463), drop v3 concurrently (464),
	// and admit gcp/cloudflare cross-scope completion producers (465).
	"463_fact_work_items_cross_scope_source_v4_idx.sql":      "193e8b3399c1b1c24f31373f2f90a8023bf8d4d81276d9f6220292fd8cbb8db8",
	"464_drop_fact_work_items_cross_scope_source_v3_idx.sql": "d10a6e51e5d018e099b3a9f9075caa0499d21995ef66ac76a481ef184a5184d2",
	"465_cloudflare_cross_scope_completion_producers.sql":    "a3d40c38ee1080a23ae43c4317c118c5c9605bb718f834d65088e7c1e57dc557",
	// #12230: kubernetes_live_objects_current live Kubernetes object read model.
	"466_kubernetes_live_objects_current.sql": "f04cff98e7a85bbc4711fb367fcbcfa044b457b79fa24233d8b55caefeea5266",
	// #12419: concurrent partial indexes for set-based cloud resource summary,
	// management_origin filtering, and raw_identity/ARN keyspace bridging.
	"467_graph_node_owner_cloud_resource_raw_identity_idx.sql":    "4469a962cbce2067973f6b4537d3dbda60851fe22a5026eef1586ef463f3a311",
	"468_fact_records_cloud_resource_identity_origin_raw_idx.sql": "fc645ca7c2d59149b9a92badb2b6fe87ed0d6a28b1dbbdfe8d8332ab9e536e23",
	"469_fact_records_cloud_resource_identity_raw_idx.sql":        "3e2fa60e545168143ab08002b1177e91a096714bfbe6c73d62db0725395a1c23",
	"470_graph_node_owner_cloud_resource_managed_origin_idx.sql":  "2f4e17949bfd39190064a90b3219dde79309f3a5d2c1f3fa475cafaeb3aec17c",
	// #12232: kubernetes_live_objects_current read indexes (environment browse,
	// node instance type, per-cluster freshness, name trigram).
	"471_kubernetes_live_objects_current_read_idx.sql": "515afd98cd41cd7a2359841abfce41146b0267fa96ed553762621dec963d7721",
	// #12420: exclude AWS Secrets Manager & KMS ARNs from hardcoded secret findings
	// and add per-repository content coverage summary rollup table.
	"472_content_file_secret_lines_arn_exclusion.sql": "6d542dbe729873dd759c088306724a02159b035beae1194234b291f0657da61f",
	"473_repository_content_coverage_summaries.sql":   "75d79f4c3e274286c5e6abd1fece927077854e7a06170188d8777b228c1a245c",
	// #12235: observability_assets_current, pagerduty_entities_current, and
	// incidents_current read models with fleet search indexes.
	"474_observability_pagerduty_read_models.sql": "60e735041e661579a26a5061a039753119b6b81211da281395e4fe49ffb7be87",
	// #12415: idempotent backfill for repository_content_coverage_summaries.
	"475_backfill_repository_content_coverage_summaries.sql": "550f6f10703d09843d091765b65cf67213b8f8e5ffaf58e98a139ae928fd4406",
	// #12445: runtime-context exception partial index and active EPSS scan
	// anchor for the supply-chain impact findings and readiness reads.
	"476_fact_records_runtime_context_exception_idx.sql":      "b0ddbc1d3a816dae71253ef9cc4ff50887c9d878b5260390f1ba5309931b9831",
	"477_fact_records_vulnerability_epss_active_scan_idx.sql": "78e630662bddcef4204e4e3240b3d0eccd7525d94d2ccc910e6be5c8602b0bba",
	// #12415: materialize legacy fact_records scan in container_image_identity_current_supports
	// and add covering partial index on supply_chain_impact_canonical_winners for unscoped rollups.
	"478_container_image_identity_current_supports_legacy_materialized.sql": "d0a4bd4b0353289d5aef0b547eb7281a13aba3929b7d8c8f61b888bc6f8b8631",
	"479_supply_chain_impact_winners_rollup_cover_idx.sql":                  "6338457eca5758d92f515d4b017c269d928412344f73a71c177005009c6ee33d",
	// #12237: concurrent fleet browse read indexes on incidents_current for GET /api/v0/incidents.
	"480_incidents_current_fleet_created_browse_idx.sql":    "6612f799eaabb789d70c74863617a85f2c6697bb0b3559c6b6c10691673e4f0f",
	"481_incidents_current_provider_status_created_idx.sql": "d356aaf4700235d32f8d6bdd32be4a8ef14a7b2bc8c1bd6499df747c08431c68",
	// #12454: cloud vulnerability posture, immutable daily snapshots, current
	// vulnerability findings, Trusted Advisor checks/resources, and AWS
	// Organizations account metadata read models.
	"482_cloud_vulnerability_posture_read_models.sql": "674eaee928844c91201ab26b65fd42c7098979da8eaa888749fb2a467bd5a738",
	// #12462: widen cross-scope completion consumer lookup index to include
	// cloud_resource_ownership_correlation and drop v4 concurrently.
	"483_fact_work_items_cross_scope_source_v5_idx.sql":      "998e81d4624904d20312f7386daa0688f36de6bae683e233659f55b1757c8c8f",
	"484_drop_fact_work_items_cross_scope_source_v4_idx.sql": "85eae1cb8d83c8e75ef7b0e46b2eb29cde5fd1205bea33bfd4e445938ae59fe5",
	"485_cloud_resource_origin_inputs.sql":                   "ae2e4d6b499e3e9ddf748237d84042fa884f191195d562490e007c268bf949c1",
	"486_cloud_resource_origin_inputs_match_idx.sql":         "e79813aa4a44e1a18144c38c18e3a87a50af9bce4bb8a197841e44279423ed15",
	"487_cloud_resource_origin_inputs_managed_idx.sql":       "0fccc14d871ded586da9c06b45eb110a83157570ecd8415da116cbc4892422d7",
	// #12470: not_before deferral column on aws_freshness_triggers for component-routed handoff.
	"488_aws_freshness_triggers_not_before.sql": "6ac6d52c7f6cfd7d235f1551d23839880beb0a95401a5f4c4cf9414cd76a8c3a",
	// #12533: exact-token array column and concurrent v3 backfill/GIN indexes on relationship_reference_candidate_keys.
	"489_relationship_reference_candidate_keys_reference_tokens.sql": "ab63580c578a13c70dc974eccfa4caf6633a3e9a776c19130070446839c1b7bd",
	"490_relationship_reference_candidate_keys_pre_v3_idx.sql":       "77cf6a1d770b21e14e692f3bdb1c5701b31b24729b4de6d92f4a693da57318df",
	"491_relationship_reference_candidate_keys_tokens_gin_idx.sql":   "6a94d6afaf8a90e1012c87518b68f8d626ef009d67f79766e6fcc1881010c3cb",
	// #12489: cloud resource list enrichment drift key indexes and key statistics.
	"492_fact_records_multi_cloud_drift_uid_idx.sql":           "a11a60c54525dc104663d930994316ab791361a45226b98051a738b00b0d2111",
	"493_fact_records_aws_cloud_drift_arn_idx.sql":             "47b117880fdf2586266d08da27aebcc9fbbd80e988e2bb0598c73f1a59a7ee33",
	"494_fact_records_cloud_resource_enrichment_key_stats.sql": "139180cf75971619a9d044beb5754379d575a7c013678ae49e5b822c86986f4a",
	// #12614: secrets/IAM trust-chain expansion partial index.
	"495_fact_records_secrets_iam_trust_chain_idx.sql": "a80f1fbff691a102c01fb09c050950dd7a6ec6752bdf892554f6080afe9a27b7",
	// #12701: terraform_remote_state reader partial index.
	"496_fact_records_terraform_remote_state_readers_idx.sql": "15e9c37d352afa32deceff55e696fbbf379fcc7dba2364f2afd1756cfc0a59e1",
	// #12257: SBOM component, scanning alert, and CI/CD run/deployment read models.
	"497_supply_chain_read_models.sql": "2bafb9aa97a06dc282950b37974b8158b342fda488c9243967e730851d7dee5f",
	// #12259: Browse keyset indexes for scanning alerts and CI/CD runs/deployments.
	"498_supply_chain_read_models_browse_indexes.sql": "3cb42cd86a274e3b4aac594ed3618e2360dff6de8106fa1a34a747229c4cb31c",
	// #12774: Operator-configurable display_label and brand_preset on identity_provider_configs.
	"499_identity_provider_configs_branding.sql": "b29da749efba8ded801c8eb1bc161df66352223c92ad72fc8166faf5a11e3908",
	// #12776: Permanent setup_completed_at seal on identity_bootstrap_credentials (DDL + #7961 DML backfill split).
	"500_identity_bootstrap_setup_completed_at.sql":           "0ffc6cabaa8048fe2122cc4f2d5e447ea18389220868c4719c18325a6255a494",
	"500b_identity_bootstrap_setup_completed_at_backfill.sql": "89786d8aa4bb91e987a7f5fd6e00f4bd370efe0702d6bc2baf0402c86342c91c",
	"501_goal5_work_items_and_vault_inventory_current.sql":    "6aea1e8c3887026e1fac6d3b758d11969678c28761e6b29f1343a6f027eba339",
	"502_goal5_gcp_iam_bindings_current.sql":                  "7d7cdb3b6aea25babd27bdad79c7410b1fedfc109660aabec5983fd0d9b82d48",
	"503_work_items_current_external_links_gin.sql":           "17fb62c302ec0273a600e61ba826bafe97e5ae47ecd147a4f51b27c35689b7af",
	"504_work_items_current_updated_browse_idx.sql":           "40b7b6cf239d54751ff3bed9c7c0d721b83dd9354befcfd03e4f6240d80fbb20",
	"505_work_items_current_components_gin_idx.sql":           "588d63703d065172a0f6503a6e504ae4440385b7e32ccc9efd0daad0026a702f",
	// #11944 Stage 2B PR1: instantaneous additive domain_family metadata DDL + immutable fact_domain_family(TEXT).
	"506_fact_records_domain_family_additive.sql": "add024b07cc3c194b61f5f3abbb1a0c9808808e8d9528fc51835e28a75343a22",
	// #12857: incident_finding_keys side table for incident-to-cloud-security-finding correlation.
	"507_incident_finding_keys.sql": "216fbff7c5f484d8c5bc57e218603037854319e573de6254bfcb03c49a663868",
	// #11944 Stage 2B PR2b: durable readiness marker and DB-cursor progress tables for online domain_family backfill.
	"508_fact_records_domain_family_backfill_markers.sql": "89c9bc341c9b6a427fd410eec5a171d23292d147e57703b75e33cfccb29948c6",
	// #12858: extend immutable fact_domain_family(TEXT) with aws_cloudtrail_activity_summary -> cloud_infra.
	"509_fact_domain_family_cloudtrail_activity_summary.sql": "8c62a400f2d03de65c554df0eb97b06fabcc0c18c70d92ed96eb898c9f44be77",
	// #11941 Wave 16A (PR3): partial concurrent index over live reducer work items in NVD baseline scopes.
	"510_fact_work_items_nvd_baseline_live_idx.sql": "f7df9d5522072359ba05111b9fb5e861f49d89603b6c1f97d1daf0c9a517b7e0",
	// #11944 Stage 2B PR3a: composite unique index over fact_records (domain_family, fact_id).
	"511_fact_records_domain_family_fact_id_uniq.sql": "93a683fd05e4d568138f00491bd1179291844ff692097da449ccf44cc927ee32",
	// #11944 Stage 2B PR3a: VALIDATE CONSTRAINT fact_records_domain_family_matches_kind_chk.
	"512_fact_records_domain_family_matches_kind_validate.sql": "f2d1942adaf1b5a377f9651e8de27e4725d23bdf0a7cf4109be6ac94de1dc99a",
	// #11944 Stage 2B Pre-PR4: replace 088's transition-table statement
	// triggers on fact_records with one FOR EACH ROW WHEN trigger.
	"513_fact_records_container_image_identity_row_guard.sql": "f00ed99c9f29bc5423c2b3e0860d3f44532d4190020e9f35008e189b47592675",
	// #11944 Stage 2B P0 hotfix: drop 511's composite unique index over
	// fact_records (domain_family, fact_id); dual unique indexes abort
	// concurrent ON CONFLICT (fact_id) with 23505 via UNIQUE_CHECK_YES.
	"514_drop_fact_records_domain_family_fact_id_uniq.sql": "1b10770b9f454464f8cff0efa36cc1893990720e9d78a70739e108192cc41cae",
	// #11944 Stage 2B PR3: ADD CONSTRAINT fact_records_domain_family_not_null
	// NOT NULL domain_family NOT VALID (metadata-only, zero scan).
	"515_fact_records_domain_family_not_null_not_valid.sql": "9b358f7285cb8a0fd8ac6bdabc5c6b11ed368afafedf52431cd98905aef17132",
	// #11944 Stage 2B PR3: VALIDATE CONSTRAINT
	// fact_records_domain_family_not_null (SHARE UPDATE EXCLUSIVE only).
	"516_fact_records_domain_family_not_null_validate.sql": "2e9d7accde509fb25c1e2acf69b291916005cb5db931d9ad9a0c9e6e1eafaf82",
	// #11944 Stage 2B PR4a part 2: shadow LIST-partition staging parent +
	// 8 fixed leaves, backfill markers/progress/delta side tables, and the
	// SECURITY DEFINER delta-capture function with its schema bound
	// statically at migration time plus REVOKE ALL FROM PUBLIC (pure DDL,
	// no-op post-cutover; Wave 25B P0 #1).
	"517_fact_records_partition_shadow.sql": "90c9bc7c286a8abe3845ce753129d5470a5896991e75d47a2f52dc31e82711c6",
	// #11944 Stage 2B PR4a part 2: the guarded CREATE TRIGGER that fires
	// 517's capture function (split the way 516 split from 515: the
	// lock-shape gate refuses migration-time EXECUTE of DML text plus
	// locking CREATE TRIGGER in one file; Wave 25B P2 #12).
	"517b_fact_records_partition_delta_trigger.sql": "d539f0da2681b2f5067a7552824628cbe9545ee7514bea44be912b6bc24d77ea",
	// Singleton resweep watermark for collector_evidence_summary so periodic
	// resweeps use write-on-change instead of rewriting every unchanged row.
	"519_collector_evidence_summary_materialization.sql": "4012b380f4c0f59bc8c8784686045b20ffa95a9ff81d6bc8b0b9e11e69182c2e",
	// Leave 30% heap headroom on collector_evidence_summary for HOT updates.
	"520_collector_evidence_summary_fillfactor.sql": "0e26835b057a46af4feaefc4c17bdbab4a783f30ff01f05d3a6c7e7aff0b2ef4",
	// Drop the redundant prefix index collector_evidence_summary_scope_gen_idx
	// (strict leading prefix of collector_evidence_summary_pkey), CONCURRENTLY.
	"521_drop_collector_evidence_summary_scope_gen_idx.sql": "72a27e35a82e3bf92a706637337b8aa2f379b10117f680e54b369871e6fc91a6",
	// Dependency statistics on the shared_projection_intents run key so the
	// code-reachability loader's per-domain completed_at tip probe is priced
	// above the acceptance_lookup_idx heap walk (#12926).
	"522_shared_projection_intents_acceptance_stats.sql": "e4daf0659687e23787b7617066f9b8e0c76cd19bd0788dfe5a819273381236ff",
	// Singleton full-resweep watermark for collector_evidence_summary so the
	// maintainer can run incremental refreshes between full resweeps (#12925).
	"523_collector_evidence_summary_full_materialization.sql": "76181d2eeff91d6c54a7d2bc0b1ff1db8f7e8c6746d544078149bde42f8f929e",
	// #12940: the five fact_records row trigger functions let a pure
	// NULL -> non-NULL domain_family backfill UPDATE through without a raise
	// or a dirty mark; function replacement only, ordered before 524.
	"523b_fact_records_stop_write_triggers_allow_domain_family_backfill.sql": "80fb274abb29f6239d104678561ed00c60b049d4ad3692cc6af0ed1ee9b6f591",
	// #11944 Stage 2B PR4b: the atomic LIST-partition cutover promoting
	// 517's shadow to live fact_records; pure DDL, no-op once
	// fact_records is partitioned.
	"524_fact_records_partition_cutover.sql": "763543ff780a760673f49beef3cd2c87535e849d484962f874033d0720a0d8aa",
	// #12975: source-only partial trigram GIN indexes for unscoped content
	// search, each one sole CREATE INDEX CONCURRENTLY statement.
	"525_content_files_source_content_lower_trgm_idx.sql":   "b820a8780c5769c767856e7ee7e576324d8bd6d1e103d430fb20ebc1350b8c08",
	"526_content_entities_source_non_lockfile_trgm_idx.sql": "0debddbf4e0469aec03ab49529daba3ff7cf4f4214d6ec34db7ac42db68529ff",
	// #12976: concurrent partial jsonb_path_ops and pg_trgm GIN indexes over
	// allowlisted non-secret cloud resource attributes on graph_node_owner.
	"527_graph_node_owner_cloud_resource_attrs_gin_idx.sql":  "db4aeb213a48a86d2c98cc5198298e2203a2bd58a06389f5db362f861472b268",
	"528_graph_node_owner_cloud_resource_attrs_trgm_idx.sql": "7b2cf3ae15fe48c1effa1db4c9ad7126ada0c26df87e62d28b7eab7211f61c9d",
	// #12918 PR 3 (Stage 5 of #11935): post-rollout drop of fact_work_item_leases
	// and obsolete rolling-upgrade triggers/functions (088, 096 x3).
	"529_drop_fact_work_item_leases_and_obsolete_triggers.sql": "d7c9fc7e3938058c8ad39a8e1117ba85d272d74cf862f28d0dd04f3059fefef9",
	// #12920 Wave 47B-1: 530 recreates
	// container_image_identity_current_supports with the
	// domain_family = 'reducer_derived' pruning predicate in its legacy arm
	// (478 text plus one predicate, security_invoker preserved); 531 drops
	// the post-soak #11944 cutover scaffolding (delta side tables, capture
	// function, shadow and rollback objects, staging schemas) behind a
	// fail-closed partitioned guard.
	"530_container_image_identity_current_supports_domain_family.sql": "2133ced37d5c69df46b970ae6bd4e0ab8bcfbe1cde2b141317d251906123bbd0",
	"531_drop_fact_records_partition_cutover_scaffolding.sql":         "6638f14cd5e2558ec6383218d5186df24fefd54b4c97b323af54e64c888f2621",
	// #12920 (Stage 5 of #11935): sole-statement DROP INDEX CONCURRENTLY IF EXISTS
	// retiring the 6 write-stopped supply_chain_impact / container_image_identity
	// indexes, the 2 unblocked kubernetes_live indexes, and the post-524 split
	// anchor_payload_trgm_idx leaves (plus defensive unsplit name).
	"532a_drop_fact_records_supply_chain_impact_active_scan_idx.sql":         "b397aed680093e15d6e8e97bea5bf38c9cb7f2169cea0983a599465a73fa48f9",
	"532b_drop_fact_records_supply_chain_impact_winners_keyed_idx.sql":       "72cab0a76f40eb5a3933dd164e5d63965cb609e199e616896d1cca62a2fa8274",
	"532c_drop_fact_records_container_image_identity_digest_idx.sql":         "381888d05a0284b96d75ee868449ab0dfaa61fa52d8c5efe8c8064b7dbafc126",
	"532d_drop_fact_records_container_image_identity_ref_idx.sql":            "8b84736352ee280f18c9f6a86919c2be073df0ada054eb25cf1dde3737862381",
	"532e_drop_fact_records_container_image_identity_outcome_idx.sql":        "05567c173d88089b4e146bbddcbaa30033641ab0dddc757d5bb970a1055812fe",
	"532f_drop_fact_records_container_image_identity_legacy_cleanup_idx.sql": "5dce3e89c4217502739c0437cc45fc5ede364fc1bd7c8662f2dae4f60f897503",
	"532g_drop_fact_records_kubernetes_live_pod_template_object_idx.sql":     "6bf42c67dd160c508d192dbfe9d534d84a57a1e497eb8825f508960edc537333",
	"532h_drop_fact_records_kubernetes_live_namespace_lookup_idx.sql":        "b898b720d7d6b846f4dc212bf8e663d12ab1ab92a3bc5685dedf2ce8f1225657",
	"532i_drop_fact_records_anchor_payload_trgm_idx_code.sql":                "23ce60611091fe6d03a76fe7d96ac50ca532359403eb9a43e33e0b420bfeae73",
	"532j_drop_fact_records_anchor_payload_trgm_idx_cloud_infra.sql":         "1b3f683c42e8d6603a76e34b5c2962435ee87ad9357feea51eeb27a636e86771",
	"532k_drop_fact_records_anchor_payload_trgm_idx.sql":                     "371d4913ec10ecc7913c30bd12ae627b8e5d882a1d05d270bf603124d98d007b",
	// #12822: stored generated envelope_present on identity_bootstrap_credentials
	// so the login role needs no SELECT (sealed_credential); DDL only (#7961).
	"533_identity_bootstrap_envelope_present.sql":      "773e093f4b065c11d019a9bffe8fd866a3e478123a3d823108afacddde8d3e6f",
	"534_security_scanning_alert_coverage_current.sql": "51e729008926398ebda58132aa2ac0af84971a4a55ec2567a08743497474e50b",
	"535_config_state_drift_repo_reopen_pending.sql":   "8419abc230ef0f6d6804a7d2c7a0a6d7745fc765c655e4367329fd9f4fcfdd1a",
	"536_scope_retirements.sql":                        "ef2d6894d38c3a3707099841fe6d08f2d72fec436d6287187d91a399f5a8ff64",
	// #12366: typed known_exploited column, covering winner v2 index, and the
	// net-zero drop of migration 366's v1 index (366 stays byte-identical).
	"537_supply_chain_impact_supports_known_exploited.sql":          "ba5f603b36ffa816efea941c3d6c3fd7cbc4ceea179b4953114fdbe5449df230",
	"538_supply_chain_impact_supports_covering_winner_v2_idx.sql":   "c98c71471dfbf14b1fa9247bdf87767ca1fa54547d96d773b7beec98232a8bca",
	"539_drop_supply_chain_impact_supports_covering_winner_idx.sql": "3ee3881a001167f0bcd46f86d422357b1c38e47453662ddf41f70dfde5f3ac2b",
	"540_infra_resource_entities_fence_unbackfilled_repos.sql":      "26f56017d2c51b712f55532812ed8ed5bcadf14cd07787d36c5a312dc3603a2b",
	// #11184: the 365 cross-scope ACK trigger also resets
	// replay_attempt_baseline alongside attempt_count (pure function DDL).
	"541_cross_scope_ack_trigger_reset_replay_baseline.sql": "22d629e23eddffbeba414e3bc470a0cbe4b1efe21d44dcd74720461e744b096f",
	// #13065: extend immutable fact_domain_family(TEXT) with security_alert.scanning_coverage -> supply_chain.
	"542_fact_domain_family_security_alert_scanning_coverage.sql": "d0e4765a17f68348449ff24211091e32fc1075dcef32fe847241f77d7feeabe9",
	// #11159: the trigger preserves cross_scope_replay_required on
	// dead_letter rows so a flagged unsafe dead letter keeps its owed rerun.
	"543_cross_scope_ack_trigger_preserve_dead_letter.sql": "547ad02ddb90724b423c5fae7dc287d7c1b7d054fd552e9a7223f630c879881b",
	"544_ingestion_scopes_security_alert_active_idx.sql":   "2c19d10fa2fb034e682e3a40a2383886d6a8a2966767058227f040881dda2559",
	// #12921 Wave 4: drop the retired audit sweep and supports dirty tables,
	// their two fact_records triggers, and the mark-dirty function; pure DDL.
	"545_drop_retired_supply_chain_impact_audit_and_supports_dirty.sql": "ebba60fe90ce6a21958244901b13ec9c13ef919130d3909689a8e27aad798e5e",
	// #10825: concurrent partial covering index on relationship_generations
	// (generation_id, scope) WHERE status = 'active' for active-generation joins.
	"546_relationship_generations_active_idx.sql": "3c80ead66c74fcf1f58d669fc9fc9dbe23fb17a58ad90d0d8c4438c66abcf9dd",
	// #11941: concurrent partial indexes for the reducer claim's
	// active_reducer_work and live_fence_keys scans over only
	// claim-eligible and live-lease rows.
	"547_fact_work_items_reducer_active_claim_idx.sql": "ee6bdcc5e4d0004e298fbf11beff012a739b0dd4bd99b45c7834aa51be475d10",
	"548_fact_work_items_reducer_live_fence_idx.sql":   "b3f92d1d9fca052731410bbe2a4a66dc773d3206d12bd59ff0b97a56ea8ae895",
	// #11941: concurrent covering (active_generation_id) INCLUDE
	// (scope_id) partial index for the stale gate's active-scope read.
	"549_ingestion_scopes_active_gen_scope_cover_idx.sql": "2916f58b43e152d80925be530d948a00cc31566edebabdad699abd3fd20b15f9",
	// #11941: concurrently drop the superseded reducer conflict claim
	// index from 005 (live fencing owns that path now).
	"550_drop_fact_work_items_reducer_conflict_claim_idx.sql": "b8e9b28edcd3e8acfbef610e956ed1b48c3116371b127050540d1d3a12e7e524",
	// #10829: single-writer per-run NVD baseline operator pause/resume controls
	// row written exclusively by the admin route.
	"551_vulnerability_nvd_baseline_controls.sql": "3ceec7e2b81cf9f09fc592dd397a1d7d4ce549d1e30b007029f33522544e3943",
	// #10822 S1: claim columns for the repository retirement runner.
	"552_repository_retirement_runner_claim.sql": "26aeb4991ddfdcfefbe5f707a540cca105dce1085db8e1f7d1625b2ae6e62d45",
	// #13189: nullable stamp-time anchor columns on
	// supply_chain_impact_winners_enrichment_first_carry.
	"553_supply_chain_impact_winners_enrichment_first_carry_anchor.sql": "6cad85feb95c728bf97561528c6372afe4c48e60a43bdb101ee82d111d46ba2c",
	// #13294: split claim-plane (ADR-0001) scanner_image authority admission
	// (validate_scanner_source_admission_v2) and attempt status entrypoint
	// (record_scanner_attempt_status_v1) without collector_instances/workflow_*.
	"554a_scanner_attempt_run_id.sql":             "c7d2630212bfd43219b5fe833299bc6d6ba7f6809efb316832abba1a0808147f",
	"554b_scanner_workflow_v1_authority.sql":      "d9a7956cdec9b3ee3d98fd61eb2d9071332a676f14c38584f9a1fedacb7cfde2",
	"555a_scanner_attempt_scan_generation_id.sql": "7744a5fd2081772ae2a0f788f1979b8b2d727e49ee77422cdb171a2c14e4d86a",
	"555b_scanner_worker_producer_v2.sql":         "9dae0e2414d2b55a504884e698c9f0cee946da746c3b787c5c99039fb3802cbc",
	// Generic CAS-fenced collector scope cursor table for non-Git satellite collectors.
	"556_collector_scope_cursors.sql": "73ebad8cd0a69dfdf3f01fbea7d96c4c658e5e9514285206d5708e5b8f16a6d4",
	// Side table indexing active CrossplaneComposition target keys per scope for cross-scope XRD redrive.
	"557_crossplane_composition_targets.sql": "7f2ab5f33b935665aff6ff225ae71efad09a75a0a47dac409f3514f9660131e3",
	// Reducer-derived owning repository for live Kubernetes objects (#13488).
	"558_kubernetes_live_object_ownership_current.sql": "b992ddec0c3868ab3cc357a3f86bee4784036de2b29003f79b5dbb3447861938",
	// Drops the four retired webhook trigger tables (seam 6 excision).
	"559_drop_retired_webhook_trigger_tables.sql": "35bbf0be16e345996864a2931b8a3edfc1d3bfb182d01f4406564230edaeffa0",
}

// validateMigrationManifest checks defs against manifest: every definition
// must be pinned with a matching checksum, and every pinned entry must still
// have a definition (a deletion is refused just like an edit).
func validateMigrationManifest(defs []Definition, manifest map[string]string) error {
	seen := make(map[string]bool, len(manifest))
	for _, def := range defs {
		name := path.Base(def.Path)
		want, ok := manifest[name]
		if !ok {
			return fmt.Errorf("migration %q is not in the checksum manifest -- #7002: append its shipped checksum instead of leaving it unpinned", name)
		}
		seen[name] = true
		if got := Checksum(def.SQL); got != want {
			return fmt.Errorf("migration %q bytes changed: manifest %s, current %s -- #7002: a shipped migration must never be edited; widen it through a new guarded migration instead",
				name, want, got)
		}
	}
	for name := range manifest {
		if !seen[name] {
			return fmt.Errorf("migration %q is pinned in the checksum manifest but missing from BootstrapDefinitions() -- #7002: a shipped migration must never be deleted", name)
		}
	}
	return nil
}

func TestMigrationChecksumManifestPinsEveryShippedMigration(t *testing.T) {
	if err := validateMigrationManifest(BootstrapDefinitions(), migrationShippedChecksums); err != nil {
		t.Fatal(err)
	}
}

// TestMigrationChecksumManifestDetectsTamperedFile is the seeded-violation
// RED half of the #7002 immutability guard: it plants a one-byte edit in
// memory (no file on disk is touched) and requires the failure to name the
// tampered file.
func TestMigrationChecksumManifestDetectsTamperedFile(t *testing.T) {
	defs := append([]Definition(nil), BootstrapDefinitions()...)
	tampered := defs[0]
	tampered.SQL += "-- #7002 seeded violation"
	defs[0] = tampered

	err := validateMigrationManifest(defs, migrationShippedChecksums)
	if err == nil {
		t.Fatal("validateMigrationManifest() = nil, want an error for a tampered migration")
	}
	if !strings.Contains(err.Error(), path.Base(tampered.Path)) {
		t.Fatalf("error %v does not name the tampered file %q", err, tampered.Path)
	}
	if !strings.Contains(err.Error(), "7002") {
		t.Fatalf("error %v does not point at #7002", err)
	}
}

// TestMigrationChecksumManifestDetectsDeletedFile is the deletion half of the
// guard: removing a shipped migration from the definitions list must fail
// loud, naming the missing file, rather than silently shrinking the applied
// set.
func TestMigrationChecksumManifestDetectsDeletedFile(t *testing.T) {
	defs := BootstrapDefinitions()
	removed := defs[0]
	without := append([]Definition(nil), defs[1:]...)

	err := validateMigrationManifest(without, migrationShippedChecksums)
	if err == nil {
		t.Fatal("validateMigrationManifest() = nil, want an error for a deleted migration")
	}
	if !strings.Contains(err.Error(), path.Base(removed.Path)) {
		t.Fatalf("error %v does not name the deleted file %q", err, removed.Path)
	}
}
