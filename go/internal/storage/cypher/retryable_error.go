// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cypher

import (
	"errors"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

const malformedNeo4jConnectivityErrorMessage = "neo4j connectivity error is missing its underlying cause"

// ErrMalformedNeo4jConnectivity is returned when a ConnectivityError carries no inner cause.
var ErrMalformedNeo4jConnectivity = errors.New(malformedNeo4jConnectivityErrorMessage)

var errMalformedNeo4jConnectivity = ErrMalformedNeo4jConnectivity

// retryableNeo4jCodes lists Neo4j error codes that are safe to retry in
// reducer materialization paths. Scoped narrowly to codes evidenced as
// transient under concurrent projector/reducer graph access.
//
// See docs/public/architecture.md and
// docs/public/deployment/service-runtimes.md for the current shared-write and
// reduction-flow contract behind these retry classifications.
var retryableNeo4jCodes = map[string]bool{
	"Neo.ClientError.Statement.EntityNotFound":        true,
	"Neo.TransientError.Transaction.DeadlockDetected": true,
}

// neo4jRetryableError wraps a Neo4j error and implements
// reducer.RetryableError for codes evidenced as transient in concurrent
// projector/reducer access patterns.
type neo4jRetryableError struct {
	inner error
	code  string
}

func (e *neo4jRetryableError) Error() string   { return e.inner.Error() }
func (e *neo4jRetryableError) Unwrap() error   { return e.inner }
func (e *neo4jRetryableError) Retryable() bool { return true }

// Code returns the Neo4j error status code recorded when this retryable error
// was classified.
func (e *neo4jRetryableError) Code() string { return e.code }

// FailureClass reports the durable graph-write-timeout failure class so a
// transient driver-retry graph write (deadlock budget exhausted, connectivity
// loss) is recorded on the retrying row under the same class as a bounded
// graph-write deadline. Producer write-timeout backpressure (#3560) scopes its
// pressure signal to this class, which keeps a graph-write retry distinguishable
// from a reducer readiness backlog that also persists as a retrying row.
func (e *neo4jRetryableError) FailureClass() string { return GraphWriteTimeoutFailureClass }

// NewNeo4jRetryableError wraps inner as a retryable graph-write error carrying
// GraphWriteTimeoutFailureClass.
func NewNeo4jRetryableError(inner error, code string) error {
	return &neo4jRetryableError{inner: inner, code: code}
}

// WrapRetryableNeo4jError inspects err for graph-write failures that are safe
// to retry from the durable reducer queue. It wraps known retryable Neo4j error
// codes, driver retry-budget exhaustion, and connectivity failures. Malformed
// connectivity errors remain terminal, and all other errors are returned
// unchanged.
func WrapRetryableNeo4jError(err error) error {
	if err == nil {
		return nil
	}
	if isMalformedNeo4jConnectivityError(err) {
		return errMalformedNeo4jConnectivity
	}
	// TransactionExecutionLimit means session.ExecuteWrite exhausted its
	// internal retry budget (typically 30s for deadlocks). The queue should
	// retry later when contention subsides.
	var txLimit *neo4jdriver.TransactionExecutionLimit
	if errors.As(err, &txLimit) {
		return &neo4jRetryableError{inner: err, code: "TransactionExecutionLimit"}
	}
	var connectivityErr *neo4jdriver.ConnectivityError
	if errors.As(err, &connectivityErr) {
		return &neo4jRetryableError{inner: err, code: "ConnectivityError"}
	}
	var neo4jErr *neo4jdriver.Neo4jError
	if !errors.As(err, &neo4jErr) {
		return err
	}
	if retryableNeo4jCodes[neo4jErr.Code] {
		return &neo4jRetryableError{inner: err, code: neo4jErr.Code}
	}
	return err
}

// HasTransactionTimeoutInUnknownOutcome detects typed timeouts inside
// driver wrappers that do not implement Unwrap. Their outer outcome remains
// unknown, so the timeout cannot grant durable replay permission.
func HasTransactionTimeoutInUnknownOutcome(err error) bool {
	if err == nil {
		return false
	}
	if IsTransactionTimedOut(err) {
		return true
	}
	var connectivityErr *neo4jdriver.ConnectivityError
	if errors.As(err, &connectivityErr) &&
		HasTransactionTimeoutInUnknownOutcome(connectivityErr.Inner) {
		return true
	}
	var transactionLimit *neo4jdriver.TransactionExecutionLimit
	if errors.As(err, &transactionLimit) {
		for _, attemptErr := range transactionLimit.Errors {
			if HasTransactionTimeoutInUnknownOutcome(attemptErr) {
				return true
			}
		}
	}
	return false
}

// HasUnknownTransactionOutcome rejects an outer connection failure or driver
// execution limit that cannot borrow a nested timeout's rollback guarantee.
func HasUnknownTransactionOutcome(err error) bool {
	var connectivityErr *neo4jdriver.ConnectivityError
	if errors.As(err, &connectivityErr) {
		return true
	}
	var transactionLimit *neo4jdriver.TransactionExecutionLimit
	return errors.As(err, &transactionLimit)
}

// IsMalformedNeo4jConnectivityError reports whether err is a ConnectivityError
// with a nil Inner cause.
func IsMalformedNeo4jConnectivityError(err error) bool {
	var connectivityErr *neo4jdriver.ConnectivityError
	return errors.As(err, &connectivityErr) && connectivityErr.Inner == nil
}

func isMalformedNeo4jConnectivityError(err error) bool {
	return IsMalformedNeo4jConnectivityError(err)
}
