// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/identity"
)

// Compatibility aliases for the identity subpackage. Existing callers keep
// using the root package surface until a later repoint moves them to the
// subpackage import directly.

// IdentitySubjectStore aliases the identity subpackage type of the same name.
type IdentitySubjectStore = identity.IdentitySubjectStore

// SetupAdminUpdate aliases the identity subpackage type of the same name.
type SetupAdminUpdate = identity.SetupAdminUpdate

// SignInPolicy aliases the identity subpackage type of the same name.
type SignInPolicy = identity.SignInPolicy

// SignInPolicyUpdate aliases the identity subpackage type of the same name.
type SignInPolicyUpdate = identity.SignInPolicyUpdate

// LocalIdentityBootstrapRecord aliases the identity subpackage type of the same name.
type LocalIdentityBootstrapRecord = identity.LocalIdentityBootstrapRecord

// LocalIdentityInvitationRecord aliases the identity subpackage type of the same name.
type LocalIdentityInvitationRecord = identity.LocalIdentityInvitationRecord

// LocalIdentityInvitationAcceptance aliases the identity subpackage type of the same name.
type LocalIdentityInvitationAcceptance = identity.LocalIdentityInvitationAcceptance

// LocalIdentityAuthContext aliases the identity subpackage type of the same name.
type LocalIdentityAuthContext = identity.LocalIdentityAuthContext

// LocalIdentityPasswordReset aliases the identity subpackage type of the same name.
type LocalIdentityPasswordReset = identity.LocalIdentityPasswordReset

// LocalIdentityMFAReset aliases the identity subpackage type of the same name.
type LocalIdentityMFAReset = identity.LocalIdentityMFAReset

// LocalIdentityDisableUser aliases the identity subpackage type of the same name.
type LocalIdentityDisableUser = identity.LocalIdentityDisableUser

// LocalIdentityBreakGlassWindow aliases the identity subpackage type of the same name.
type LocalIdentityBreakGlassWindow = identity.LocalIdentityBreakGlassWindow

// LocalIdentityBreakGlassAttempt aliases the identity subpackage type of the same name.
type LocalIdentityBreakGlassAttempt = identity.LocalIdentityBreakGlassAttempt

// LocalIdentityAPITokenCreate aliases the identity subpackage type of the same name.
type LocalIdentityAPITokenCreate = identity.LocalIdentityAPITokenCreate

// LocalIdentityAPITokenRevoke aliases the identity subpackage type of the same name.
type LocalIdentityAPITokenRevoke = identity.LocalIdentityAPITokenRevoke

// LocalIdentityAPITokenRotate aliases the identity subpackage type of the same name.
type LocalIdentityAPITokenRotate = identity.LocalIdentityAPITokenRotate

// BootstrapCredentialSeal aliases the identity subpackage type of the same name.
type BootstrapCredentialSeal = identity.BootstrapCredentialSeal

// OpenableBootstrapCredential aliases the identity subpackage type of the same name.
type OpenableBootstrapCredential = identity.OpenableBootstrapCredential

// ResetBootstrapCredentialInput aliases the identity subpackage type of the same name.
type ResetBootstrapCredentialInput = identity.ResetBootstrapCredentialInput

// BootstrapAdminTenantID aliases the identity subpackage const of the same name.
const BootstrapAdminTenantID = identity.BootstrapAdminTenantID

// BootstrapAdminWorkspaceID aliases the identity subpackage const of the same name.
const BootstrapAdminWorkspaceID = identity.BootstrapAdminWorkspaceID

// ErrBootstrapCredentialNotFound aliases the identity subpackage var of the same name.
var ErrBootstrapCredentialNotFound = identity.ErrBootstrapCredentialNotFound

// ErrBootstrapCredentialUsernameMismatch aliases the identity subpackage var of the same name.
var ErrBootstrapCredentialUsernameMismatch = identity.ErrBootstrapCredentialUsernameMismatch

// ErrLocalIdentityAdminMFARequired aliases the identity subpackage var of the same name.
var ErrLocalIdentityAdminMFARequired = identity.ErrLocalIdentityAdminMFARequired

// ErrLocalIdentityAPITokenUnavailable aliases the identity subpackage var of the same name.
var ErrLocalIdentityAPITokenUnavailable = identity.ErrLocalIdentityAPITokenUnavailable

// ErrLocalIdentityBootstrapCompleted aliases the identity subpackage var of the same name.
var ErrLocalIdentityBootstrapCompleted = identity.ErrLocalIdentityBootstrapCompleted

// ErrLocalIdentityBreakGlassUnavailable aliases the identity subpackage var of the same name.
var ErrLocalIdentityBreakGlassUnavailable = identity.ErrLocalIdentityBreakGlassUnavailable

// ErrLocalIdentityInvitationRequired aliases the identity subpackage var of the same name.
var ErrLocalIdentityInvitationRequired = identity.ErrLocalIdentityInvitationRequired

// ErrLocalIdentityMFARequiredByPolicy aliases the identity subpackage var of the same name.
var ErrLocalIdentityMFARequiredByPolicy = identity.ErrLocalIdentityMFARequiredByPolicy

// ErrLocalIdentityTransactionRequired aliases the identity subpackage var of the same name.
var ErrLocalIdentityTransactionRequired = identity.ErrLocalIdentityTransactionRequired

// ErrLocalIdentityUsernameConflict aliases the identity subpackage var of the same name.
var ErrLocalIdentityUsernameConflict = identity.ErrLocalIdentityUsernameConflict

// ErrSetupAlreadyCompleted aliases the identity subpackage var of the same name.
var ErrSetupAlreadyCompleted = identity.ErrSetupAlreadyCompleted

// ErrSetupCredentialsConsumed aliases the identity subpackage var of the same name.
var ErrSetupCredentialsConsumed = identity.ErrSetupCredentialsConsumed

// ErrSignInPolicyGuardrailNoProvenProvider aliases the identity subpackage var of the same name.
var ErrSignInPolicyGuardrailNoProvenProvider = identity.ErrSignInPolicyGuardrailNoProvenProvider

// ErrSignInPolicyGuardrailNoSSOAdminProof aliases the identity subpackage var of the same name.
var ErrSignInPolicyGuardrailNoSSOAdminProof = identity.ErrSignInPolicyGuardrailNoSSOAdminProof

// ErrSignInPolicyTimeoutOrdering aliases the identity subpackage var of the same name.
var ErrSignInPolicyTimeoutOrdering = identity.ErrSignInPolicyTimeoutOrdering

// BootstrapCredentialAAD aliases the identity subpackage var of the same name.
var BootstrapCredentialAAD = identity.BootstrapCredentialAAD

// IdentitySubjectSchemaSQL aliases the identity subpackage var of the same name.
var IdentitySubjectSchemaSQL = identity.IdentitySubjectSchemaSQL

// NewIdentitySubjectStore aliases the identity subpackage var of the same name.
var NewIdentitySubjectStore = identity.NewIdentitySubjectStore
