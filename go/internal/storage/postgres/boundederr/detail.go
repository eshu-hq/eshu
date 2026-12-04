// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package boundederr

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"syscall"

	"github.com/jackc/pgx/v5/pgconn"
)

const (
	// textWithheld opens the record detail that replaces the driver's text.
	textWithheld = "driver error text withheld"
	// dataExceptionWithheld replaces a class 22 server message.
	dataExceptionWithheld = "data exception message withheld"
	// maxErrorTypes bounds the wrapped-error chain the detail names.
	maxErrorTypes = 6
)

// sentinelCauses are the fixed-text errors a withheld detail may name.
var sentinelCauses = []error{
	context.DeadlineExceeded, io.ErrUnexpectedEOF, io.EOF,
	pgconn.ErrConnClosed, driver.ErrBadConn,
}

// detail is the postgres_store.error value for a failure. A bound argument must
// not reach it (eshu-hq/eshu#12063), so driver text is kept only where pgx
// cannot have written one into it:
//
//   - a server error: only the PgError's severity, message, and SQLSTATE, not
//     the text of anything wrapping it. A class 22 (data exception) message is
//     withheld because the server echoes the rejected value in it. This check
//     runs first and looks at every PgError in the tree (pgErrorOf), so it also
//     covers a statement a connect hook ran on any host of a multi-host DSN.
//   - a connect failure pgx reports as a *pgconn.ConnectError: the text names
//     the connection target and the dial, TLS, authentication, or hook cause.
//     pgconn builds it around its own dial and startup errors and around the
//     pgconn ValidateConnect and AfterConnect hooks. Those hooks get a
//     *pgconn.PgConn, whose statement calls take already-encoded arguments, so
//     pgx's encoder, which writes the value into its error, never runs there.
//
// A stdlib OptionAfterConnect hook runs statements through *pgx.Conn, so it can
// bind an argument, and its failure is not a ConnectError. A class 22 server
// error from it is withheld by the first rule, another server error keeps the
// PgError's text, and a failure with no server error, such as an encode
// failure, is withheld like any other.
//
// Every other failure is described by its Go types and by causes whose text is
// fixed or built from the network stack.
func detail(operation string, cause error) string {
	pgErr := pgErrorOf(cause)
	if pgErr != nil && isDataException(pgErr.Code) {
		return dataExceptionWithheld + " (SQLSTATE " + pgErr.Code + ")"
	}
	var connectErr *pgconn.ConnectError
	if operation == opConnect && errors.As(cause, &connectErr) {
		return truncate(cause.Error(), maxErrorText)
	}
	if pgErr != nil {
		return truncate(pgErr.Error(), maxErrorText)
	}
	text := textWithheld + "; types=" + errorTypes(cause)
	if causes := fixedCauses(cause); len(causes) > 0 {
		text += "; cause=" + strings.Join(causes, ", ")
	}
	return truncate(text, maxErrorText)
}

// errorTypes names the dynamic type of each error in the wrap chain. A type name
// is part of the program, never of a request.
func errorTypes(err error) string {
	var types []string
	for ; err != nil && len(types) < maxErrorTypes; err = errors.Unwrap(err) {
		types = append(types, fmt.Sprintf("%T", err))
	}
	return strings.Join(types, ",")
}

// fixedCauses names what a connection or context fault was without reading any
// wrapper's text: the network operation and peer address, the system call
// errno, a network timeout, and the sentinelCauses.
func fixedCauses(err error) []string {
	var causes []string
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		operation := opErr.Op + " " + opErr.Net
		if opErr.Addr != nil {
			operation += " " + opErr.Addr.String()
		}
		causes = append(causes, operation)
		if opErr.Timeout() {
			causes = append(causes, "i/o timeout")
		}
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		causes = append(causes, errno.Error())
	}
	for _, sentinel := range sentinelCauses {
		if errors.Is(err, sentinel) {
			causes = append(causes, sentinel.Error())
		}
	}
	return causes
}

// pgErrorOf returns the PgError a record reports for err, or nil. pgconn joins
// every host's failure into one ConnectError, and errors.As stops at the first
// PgError in that tree, so this walks all of it, through Unwrap() error and
// Unwrap() []error: a class 22 error anywhere wins, because its message can
// echo a bound value. Without one it returns the first PgError in errors.As
// order.
func pgErrorOf(err error) *pgconn.PgError {
	var first *pgconn.PgError
	var walk func(error) *pgconn.PgError
	walk = func(err error) *pgconn.PgError {
		if err == nil {
			return nil
		}
		if pgErr, ok := err.(*pgconn.PgError); ok { //nolint:errorlint // walking the tree by hand, see above
			if isDataException(pgErr.Code) {
				return pgErr
			}
			if first == nil {
				first = pgErr
			}
		}
		switch wrapper := err.(type) { //nolint:errorlint // walking the tree by hand, see above
		case interface{ Unwrap() error }:
			return walk(wrapper.Unwrap())
		case interface{ Unwrap() []error }:
			for _, inner := range wrapper.Unwrap() {
				if found := walk(inner); found != nil {
					return found
				}
			}
		}
		return nil
	}
	if found := walk(err); found != nil {
		return found
	}
	return first
}

// isDataException reports whether code is in SQLSTATE class 22, whose messages
// the server builds from the rejected value.
func isDataException(code string) bool { return strings.HasPrefix(code, "22") }
