// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import contractfailure "github.com/eshu-hq/eshu/go/internal/contract/failure"

// TransientSQLState returns the PostgreSQL SQLSTATE in err's chain when it
// names a condition that a later attempt can outlive, and false otherwise. The
// set is closed: query_canceled (57014), lock_not_available (55P03),
// deadlock_detected (40P01), serialization_failure (40001), the shutdown states
// (57P01, 57P02, 57P03), too_many_connections (53300), and the PostgreSQL
// connection-exception class (08000, 08001, 08003, 08004, 08006, 08007, 08P01).
// It reads the code only, never the message.
var TransientSQLState = contractfailure.TransientSQLState
