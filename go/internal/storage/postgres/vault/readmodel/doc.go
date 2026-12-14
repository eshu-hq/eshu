// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package readmodel persists vault_inventory_current, the #12262 structural
// inventory of HashiCorp Vault created by migration 501.
//
// One row is one Vault object keyed by (scope_id, entity_kind, entity_key):
// auth mounts, auth roles, ACL policies, secret engine mounts, KV metadata,
// identity entities, aliases, and groups, each keyed by its collector join
// key. [Store.Replace] applies one scope generation inside a single
// transaction under the scope's vault_inventory_current advisory lock
// (package fenced): entries upsert under the #12769 generation-aware fence,
// tombstones delete under the same fence, and a complete snapshot
// ([Write.Snapshot] set) prunes the scope's rows it no longer lists when the
// snapshot fence strictly outranks them. A partial generation (the collector
// reported a coverage warning) never prunes, so an unreadable path does not
// erase rows. A write whose generation is no longer the scope's active
// generation changes nothing and reports [Result.Superseded].
//
// SECURITY INVARIANT: no column and no field of [Entry], [Rule], or
// [Metadata] holds a secret value, token, lease, or credential. Metadata is a
// closed struct, never a map, and omits free-text descriptions and lease
// TTLs. security_test.go enforces the invariant by reflection.
//
// Decoding fact payloads and calling this writer belong to the reducer vault
// inventory projector; this package must not import reducer, projector, or
// query packages.
package readmodel
