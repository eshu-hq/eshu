#!/usr/bin/env python3
"""Assembled PACKAGES for live-postgres-readiness (generated).

Do not edit by hand; regenerate with
`python3 scripts/generate/live-postgres-readiness.py`.
"""

from live_postgres_readiness_inventory_gen_cmd_bootstrap_index import TABLE as _TABLE_00
from live_postgres_readiness_inventory_gen_cmd_derived_planner import TABLE as _TABLE_01
from live_postgres_readiness_inventory_gen_internal_app_reducer_maintenance import TABLE as _TABLE_02
from live_postgres_readiness_inventory_gen_internal_collector_conformance_cursor import TABLE as _TABLE_03
from live_postgres_readiness_inventory_gen_internal_reducer_freshness_links import TABLE as _TABLE_04
from live_postgres_readiness_inventory_gen_internal_reducer_maintenance_retention import TABLE as _TABLE_05
from live_postgres_readiness_inventory_gen_internal_reducer_maintenance_retire import TABLE as _TABLE_06
from live_postgres_readiness_inventory_gen_internal_reducer_status_summary import TABLE as _TABLE_07
from live_postgres_readiness_inventory_gen_internal_storage_postgres_part1 import TABLE as _TABLE_08
from live_postgres_readiness_inventory_gen_internal_storage_postgres_part2 import TABLE as _TABLE_09
from live_postgres_readiness_inventory_gen_internal_storage_postgres_part3 import TABLE as _TABLE_10
from live_postgres_readiness_inventory_gen_internal_storage_postgres_part4 import TABLE as _TABLE_11
from live_postgres_readiness_inventory_gen_internal_storage_postgres_part5 import TABLE as _TABLE_12
from live_postgres_readiness_inventory_gen_internal_storage_postgres_activation import TABLE as _TABLE_13
from live_postgres_readiness_inventory_gen_internal_storage_postgres_aws_drift import TABLE as _TABLE_14
from live_postgres_readiness_inventory_gen_internal_storage_postgres_backfill import TABLE as _TABLE_15
from live_postgres_readiness_inventory_gen_internal_storage_postgres_backfill_targeted import TABLE as _TABLE_16
from live_postgres_readiness_inventory_gen_internal_storage_postgres_cicd import TABLE as _TABLE_17
from live_postgres_readiness_inventory_gen_internal_storage_postgres_cloud_drift import TABLE as _TABLE_18
from live_postgres_readiness_inventory_gen_internal_storage_postgres_code_drifted import TABLE as _TABLE_19
from live_postgres_readiness_inventory_gen_internal_storage_postgres_code_reachability import TABLE as _TABLE_20
from live_postgres_readiness_inventory_gen_internal_storage_postgres_collector import TABLE as _TABLE_21
from live_postgres_readiness_inventory_gen_internal_storage_postgres_collectorcursor import TABLE as _TABLE_22
from live_postgres_readiness_inventory_gen_internal_storage_postgres_config_artifacts import TABLE as _TABLE_23
from live_postgres_readiness_inventory_gen_internal_storage_postgres_containerimage import TABLE as _TABLE_24
from live_postgres_readiness_inventory_gen_internal_storage_postgres_content import TABLE as _TABLE_25
from live_postgres_readiness_inventory_gen_internal_storage_postgres_contentsearch import TABLE as _TABLE_26
from live_postgres_readiness_inventory_gen_internal_storage_postgres_coordination import TABLE as _TABLE_27
from live_postgres_readiness_inventory_gen_internal_storage_postgres_deltaunion import TABLE as _TABLE_28
from live_postgres_readiness_inventory_gen_internal_storage_postgres_facts_active import TABLE as _TABLE_29
from live_postgres_readiness_inventory_gen_internal_storage_postgres_facts_store import TABLE as _TABLE_30
from live_postgres_readiness_inventory_gen_internal_storage_postgres_gomodules import TABLE as _TABLE_31
from live_postgres_readiness_inventory_gen_internal_storage_postgres_infra_inventory import TABLE as _TABLE_32
from live_postgres_readiness_inventory_gen_internal_storage_postgres_ingestion import TABLE as _TABLE_33
from live_postgres_readiness_inventory_gen_internal_storage_postgres_maintenance import TABLE as _TABLE_34
from live_postgres_readiness_inventory_gen_internal_storage_postgres_membership import TABLE as _TABLE_35
from live_postgres_readiness_inventory_gen_internal_storage_postgres_migrations import TABLE as _TABLE_36
from live_postgres_readiness_inventory_gen_internal_storage_postgres_observer import TABLE as _TABLE_37
from live_postgres_readiness_inventory_gen_internal_storage_postgres_ownedpackage import TABLE as _TABLE_38
from live_postgres_readiness_inventory_gen_internal_storage_postgres_poison import TABLE as _TABLE_39
from live_postgres_readiness_inventory_gen_internal_storage_postgres_queue_projector import TABLE as _TABLE_40
from live_postgres_readiness_inventory_gen_internal_storage_postgres_queue_reducer import TABLE as _TABLE_41
from live_postgres_readiness_inventory_gen_internal_storage_postgres_readiness_wait import TABLE as _TABLE_42
from live_postgres_readiness_inventory_gen_internal_storage_postgres_recovery import TABLE as _TABLE_43
from live_postgres_readiness_inventory_gen_internal_storage_postgres_relationship import TABLE as _TABLE_44
from live_postgres_readiness_inventory_gen_internal_storage_postgres_retention_generation import TABLE as _TABLE_45
from live_postgres_readiness_inventory_gen_internal_storage_postgres_retention_relationships import TABLE as _TABLE_46
from live_postgres_readiness_inventory_gen_internal_storage_postgres_retirement import TABLE as _TABLE_47
from live_postgres_readiness_inventory_gen_internal_storage_postgres_retirement_store import TABLE as _TABLE_48
from live_postgres_readiness_inventory_gen_internal_storage_postgres_scannerimage import TABLE as _TABLE_49
from live_postgres_readiness_inventory_gen_internal_storage_postgres_search import TABLE as _TABLE_50
from live_postgres_readiness_inventory_gen_internal_storage_postgres_search_index_retention import TABLE as _TABLE_51
from live_postgres_readiness_inventory_gen_internal_storage_postgres_security_alerts_retirement import TABLE as _TABLE_52
from live_postgres_readiness_inventory_gen_internal_storage_postgres_serviceevidence import TABLE as _TABLE_53
from live_postgres_readiness_inventory_gen_internal_storage_postgres_status_summary import TABLE as _TABLE_54
from live_postgres_readiness_inventory_gen_internal_storage_postgres_supply_advisory import TABLE as _TABLE_55
from live_postgres_readiness_inventory_gen_internal_storage_postgres_supply_evidence import TABLE as _TABLE_56
from live_postgres_readiness_inventory_gen_internal_storage_postgres_supply_fanout import TABLE as _TABLE_57
from live_postgres_readiness_inventory_gen_internal_storage_postgres_supply_impact import TABLE as _TABLE_58
from live_postgres_readiness_inventory_gen_internal_storage_postgres_supply_winners import TABLE as _TABLE_59
from live_postgres_readiness_inventory_gen_internal_storage_postgres_tfstate import TABLE as _TABLE_60
from live_postgres_readiness_inventory_gen_internal_storage_postgres_vulnerability import TABLE as _TABLE_61
from live_postgres_readiness_inventory_gen_internal_storage_postgres_wake import TABLE as _TABLE_62
from live_postgres_readiness_inventory_gen_internal_storage_postgres_webhook import TABLE as _TABLE_63
from live_postgres_readiness_inventory_gen_internal_storage_postgres_workflow_control import TABLE as _TABLE_64
from live_postgres_readiness_inventory_gen_tools_cmd_ifa import TABLE as _TABLE_65


PACKAGES = {}
for _table in (
    _TABLE_00,
    _TABLE_01,
    _TABLE_02,
    _TABLE_03,
    _TABLE_04,
    _TABLE_05,
    _TABLE_06,
    _TABLE_07,
    _TABLE_08,
    _TABLE_09,
    _TABLE_10,
    _TABLE_11,
    _TABLE_12,
    _TABLE_13,
    _TABLE_14,
    _TABLE_15,
    _TABLE_16,
    _TABLE_17,
    _TABLE_18,
    _TABLE_19,
    _TABLE_20,
    _TABLE_21,
    _TABLE_22,
    _TABLE_23,
    _TABLE_24,
    _TABLE_25,
    _TABLE_26,
    _TABLE_27,
    _TABLE_28,
    _TABLE_29,
    _TABLE_30,
    _TABLE_31,
    _TABLE_32,
    _TABLE_33,
    _TABLE_34,
    _TABLE_35,
    _TABLE_36,
    _TABLE_37,
    _TABLE_38,
    _TABLE_39,
    _TABLE_40,
    _TABLE_41,
    _TABLE_42,
    _TABLE_43,
    _TABLE_44,
    _TABLE_45,
    _TABLE_46,
    _TABLE_47,
    _TABLE_48,
    _TABLE_49,
    _TABLE_50,
    _TABLE_51,
    _TABLE_52,
    _TABLE_53,
    _TABLE_54,
    _TABLE_55,
    _TABLE_56,
    _TABLE_57,
    _TABLE_58,
    _TABLE_59,
    _TABLE_60,
    _TABLE_61,
    _TABLE_62,
    _TABLE_63,
    _TABLE_64,
    _TABLE_65,
):
    for _package, _files in _table.items():
        PACKAGES.setdefault(_package, {}).update(_files)
