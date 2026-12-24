// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Config/state spurious-mismatch pairing for PostgresDriftEvidenceLoader
// (issue #5572 follow-up).
//
// drift_evidence_module_confidence.go already flags a config-side
// ResourceRow low-confidence when its address depended on an unresolved
// module-prefix fallback. That alone is only half the fix. An unresolved
// module prefix does not just make ONE address uncertain — it makes the
// config/state JOIN KEY wrong, which produces a spurious MISMATCH PAIR:
//
//   - the config-side row lands at the fallback address (root-module shape,
//     or a masked, too-shallow prefix for the depth_exceeded case), and
//   - the state-side row for the SAME real resource carries Terraform's own,
//     correct, prefixed address.
//
// Because the two addresses differ, mergeDriftRows's address-keyed union
// never joins them: it emits a config-only "added_in_config" candidate at
// the fallback address AND a state-only "added_in_state" candidate at the
// real address. Only the config-only half carried ModuleResolutionReason
// before this file existed, so an operator querying outcome=exact still saw
// the state-only half of a finding this feature exists specifically to flag
// as uncertain.
//
// pairSpuriousModuleMismatches closes that gap by mirroring
// ModuleResolutionReason onto the paired state-only row, but only when the
// pairing is unambiguous. See resourceAddressKey and
// pairSpuriousModuleMismatches's own doc comments for why a blind
// <type>.<name> match is not safe to apply universally: Terraform's own
// singleton-resource module convention ("aws_s3_bucket.this",
// "aws_iam_role.this", …) means the same resource key legitimately recurs
// across unrelated modules, so this file refuses to guess whenever more than
// one candidate shares a key on either side.
//
// KNOWN, INTENTIONAL GAP: a `count`/`for_each` resource with more than one
// live instance NEVER pairs, even when every instance is genuinely part of
// the same spurious mismatch. resourceAddressKey strips per-instance index
// suffixes so same-resource instances share one key (see its own doc
// comment), which means N>1 instances make that key ambiguous on the state
// side — the correct, conservative outcome per this file's "refuse rather
// than guess" contract, since a spurious mismatch genuinely cannot be
// attributed to one of several siblings. Those findings stay "exact" rather
// than "derived" until an address-level (not just resource-level) pairing
// strategy is designed; see the resourceAddressKey doc comment for the
// exact guarantee this mechanism does and does not provide.
package tfstate

import (
	"github.com/eshu-hq/eshu/go/internal/correlation/drift/tfconfigstate"
)

// resourceAddressKey returns a pairing key for a canonical Terraform
// resource address: "TYPE.NAME" (or, for a state-side data source,
// "data.TYPE.NAME" — see the "data. prefix" section below), with any
// leading "module.<name>[<index>]." chain AND any trailing per-instance
// "[INDEX]" suffix stripped.
//
// TWO independent things are stripped, found by two separate reviewers of
// this same file, and both required for the key to mean "the same logical
// resource, regardless of where it sits in the module tree or which
// instance it is":
//
//  1. Leading module prefixes, via FRONT-stripping rather than taking the
//     last two dot-separated segments. A full Terraform address is built
//     left-to-right as ("module.<name>[<index>]." )* "TYPE.NAME[INDEX]",
//     and EITHER a module call's own name (`module.vpc["a.b"].aws_x.y`) OR
//     a for_each instance's index key
//     (`aws_route53_record.this["api.example.com"]`) can itself contain a
//     literal "." or "]" inside its quoted brackets. This function's
//     earlier shape — `strings.Split(address, ".")`, keep the last two
//     segments — took the LAST two "." positions regardless of what
//     produced them, so it silently truncated mid-index on any dotted key:
//     empirically-run proof showed `aws_route53_record.this["api.example.com"]`
//     and the UNRELATED `aws_acm_certificate.cert["www.example.com"]` both
//     collapsing to the identical wrong key `example.com"]`. Front-stripping
//     instead walks the address from the LEFT, consuming and discarding one
//     "module.<name>[<index>]." segment at a time (skipModuleNameSegment),
//     so bracket/quote content is never mistaken for a "." boundary.
//
//  2. A trailing per-instance index suffix, via stripTrailingIndexSuffix.
//     Config-side rows NEVER carry one — the parser only sees a static
//     resource block, with no notion of how many instances a
//     `count`/`for_each` produces (configRowFromParserEntry builds
//     addresses as exactly `TYPE.NAME`, nothing more). State-side rows for
//     an indexed resource ALWAYS carry one — the satellite
//     eshu-hq/eshu-collector-terraform-state parser's resourceAddress
//     appends "[index:<N>]" for a `count` instance or "[key:<hash>]" for a
//     `for_each` instance. Without stripping, a config-only "aws_instance.web"
//     could never equal a state-only "aws_instance.web[index:0]" —
//     pairSpuriousModuleMismatches was a silent no-op for EVERY
//     count/for_each resource, found by a second, independent review pass;
//     the first fix (front-stripping module prefixes alone) never touched
//     this suffix at all.
//
// The "data." prefix (deliberate decision, not an oversight): when present,
// it is preserved as part of the returned key, NOT stripped. Terraform
// itself treats a data source and a managed resource of the same TYPE.NAME
// as entirely different resources, so collapsing "data.aws_ami.ubuntu" and
// "aws_ami.ubuntu" to one key — which the old last-two-segments shape did —
// risks pairing two unrelated resources. In practice this collision can
// only threaten the STATE side of a pairing: PostgresDriftEvidenceLoader's
// config-only rows are always built from the parser's `terraform_resources`
// bucket (drift_evidence.go's emitConfigRowsForEntry), and `data`
// blocks are parsed into the SEPARATE `terraform_data_sources` bucket that
// loader never reads, so a config-only row can never carry a
// "data." prefix. The collector DOES emit a "data."-prefixed
// terraform_state_resource fact for a state-side data source
// (the satellite eshu-hq/eshu-collector-terraform-state parser's
// resourceAddress,
// `if resource.Mode == "data" { prefix += "data." }`), so a state-only row
// legitimately can. Preserving the prefix here — rather than special-casing
// it away — keeps such a row from silently colliding with an unrelated
// managed resource sharing the same type and name; it falls out naturally
// from front-stripping ONLY "module." segments and leaving everything else
// (other than the trailing index) untouched.
//
// Bracket/quote handling: the scan (skipModuleNameSegment,
// hasResourceTypeNameShape, stripTrailingIndexSuffix) tracks bracket depth
// and double-quote state, so a "." or "]" inside a quoted index string is
// never mistaken for a segment boundary. It does not handle a literal
// double-quote character escaped inside a quoted index key (vanishingly
// rare in practice — a for_each key that itself contains a `"`); such an
// address either fails a structural-validity check (returns false, refusing
// to pair) or, if it happens to parse to some other shape, cannot silently
// collide with a GENUINE resource's key, since real Terraform addresses
// never contain an unescaped `"` outside a quoted index.
//
// What this function does NOT guarantee: it does not by itself prevent
// pairSpuriousModuleMismatches from mirroring a reason onto the wrong
// resource. It only guarantees that two addresses naming the SAME logical
// resource (same type, same name, same module path, any instance) produce
// the SAME key, and that two addresses naming genuinely DIFFERENT resources
// (different type, different name, or an unrelated data source) never do.
// Turning "same key" into "safe to pair" is pairSpuriousModuleMismatches's
// job — see its own doc comment for the unambiguous-cardinality contract
// that does the actual safety work, including why a `count`/`for_each`
// resource with more than one live instance correctly REFUSES to pair (a
// spurious mismatch cannot be attributed to one of several sibling
// instances) even though every instance shares one key here.
//
// Callers MUST treat ok == false as "refuse to pair," never as "pair
// anyway." Delegates to the shared normalizer in internal/correlation/drift/tfconfigstate.
func resourceAddressKey(address string) (string, bool) {
	return tfconfigstate.ResourceAddressKey(address)
}

// StripTrailingIndexSuffix strips a well-formed trailing per-instance "[...]"
// index suffix while preserving any module "[...]" prefixes.
func StripTrailingIndexSuffix(address string) (string, bool) {
	return tfconfigstate.StripTrailingIndexSuffix(address)
}

// pairSpuriousModuleMismatches mirrors ModuleResolutionReason from a
// config-only row onto its paired state-only row when an unresolved
// module-prefix chain produced a spurious added_in_config/added_in_state
// mismatch pair (see this file's package doc comment). Mutates the
// `state` map's ResourceRow values in place; `config` is read-only.
//
// A pairing is applied ONLY when it is unambiguous: exactly one
// low-confidence config-only row and exactly one state-only row share the
// same resourceAddressKey. "Config-only" and "state-only" here means the
// row's address is absent from the OTHER map entirely — i.e. exactly the
// membership test classify.go's classifyAddedInConfig/classifyAddedInState
// already require, so this function only ever touches rows that were going
// to become an added_in_config/added_in_state pair regardless.
//
// The unambiguous-only restriction bounds the false-pairing risk of matching
// on resource type+name alone: Terraform's own idiomatic "singleton
// resource" naming convention (terraform-aws-modules's "aws_s3_bucket.this",
// "aws_iam_role.this", and similar) means the same <type>.<name> key
// routinely recurs across unrelated, independently-resolved modules, and a
// `count`/`for_each` resource legitimately produces MULTIPLE state instances
// sharing one key (resourceAddressKey strips the per-instance index — see
// its own doc comment). Pairing on a 1:2+ or 2+:1 collision would risk
// mirroring the reason onto a genuinely unrelated resource that merely
// shares a name, or arbitrarily picking one sibling instance out of several
// equally-plausible candidates — worse than leaving the known gap, because
// it would manufacture a false "derived" downgrade on a real, independent
// finding. Refusing ambiguous collisions accepts a narrower,
// explicitly-scoped miss (the loader will not pair when a repo has an
// unrelated resource sharing the exact same key, and will not pair ANY
// instance of a multi-instance count/for_each resource) in exchange for a
// real, provable guarantee: THIS cardinality check never manufactures a
// false pairing on its own. That guarantee is only as good as
// resourceAddressKey's own promise that same-key implies same-resource and
// different-resource implies different-key — a promise this file's own
// history shows is worth re-verifying whenever the address grammar this
// function parses changes, not asserting as self-evident (see
// resourceAddressKey's doc comment for the exact, narrower claim it makes).
func pairSpuriousModuleMismatches(
	config, state map[string]*tfconfigstate.ResourceRow,
) {
	configOnlyByKey := map[string][]string{}
	for address, row := range config {
		if row.ModuleResolutionReason == "" {
			continue
		}
		if _, inState := state[address]; inState {
			continue
		}
		key, ok := resourceAddressKey(address)
		if !ok {
			continue
		}
		configOnlyByKey[key] = append(configOnlyByKey[key], address)
	}
	if len(configOnlyByKey) == 0 {
		return
	}

	stateOnlyByKey := map[string][]string{}
	for address := range state {
		if _, inConfig := config[address]; inConfig {
			continue
		}
		key, ok := resourceAddressKey(address)
		if !ok {
			continue
		}
		stateOnlyByKey[key] = append(stateOnlyByKey[key], address)
	}

	for key, configAddresses := range configOnlyByKey {
		if len(configAddresses) != 1 {
			continue
		}
		stateAddresses := stateOnlyByKey[key]
		if len(stateAddresses) != 1 {
			continue
		}
		reason := config[configAddresses[0]].ModuleResolutionReason
		state[stateAddresses[0]].ModuleResolutionReason = reason
	}
}
