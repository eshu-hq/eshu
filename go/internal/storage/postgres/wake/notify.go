// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package wake

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"sync"
)

const (
	notifySingleChannelSQL = `SELECT pg_notify($1, '')`
	notifyMultiChannelSQL  = `SELECT pg_notify(ch, '') FROM unnest($1::text[]) AS ch`
)

// Execer is the minimal execution surface needed to emit transactional
// pg_notify calls. *sql.DB, *sql.Tx, db.ExecQueryer, and db.Transaction all
// satisfy it.
type Execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

type txCoalescerKey struct{}

type txCoalescer struct {
	mu       sync.Mutex
	notified map[string]struct{}
}

// WithTxCoalescer attaches a transaction-scoped channel coalescer to ctx so
// repeated Notify calls inside one transaction emit pg_notify at most once per
// distinct channel.
func WithTxCoalescer(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if existing, ok := ctx.Value(txCoalescerKey{}).(*txCoalescer); ok && existing != nil {
		return ctx
	}
	return context.WithValue(ctx, txCoalescerKey{}, &txCoalescer{
		notified: make(map[string]struct{}),
	})
}

func coalescerFromContext(ctx context.Context) *txCoalescer {
	if ctx == nil {
		return nil
	}
	c, _ := ctx.Value(txCoalescerKey{}).(*txCoalescer)
	return c
}

// Notify emits coalesced pg_notify calls on execer for the distinct valid
// channels in channels. When ctx carries a WithTxCoalescer, any channel
// already notified in that transaction is skipped so pg_notify fires at most
// once per distinct channel per transaction. PostgreSQL delivers notifications
// atomically on COMMIT and discards them on ROLLBACK.
func Notify(ctx context.Context, execer Execer, channels ...string) error {
	if execer == nil || len(channels) == 0 {
		return nil
	}

	coalescer := coalescerFromContext(ctx)
	pending := filterDistinctChannels(coalescer, channels)
	if len(pending) == 0 {
		return nil
	}

	var err error
	if len(pending) == 1 {
		_, err = execer.ExecContext(ctx, notifySingleChannelSQL, pending[0])
	} else {
		_, err = execer.ExecContext(ctx, notifyMultiChannelSQL, pending)
	}
	if err != nil {
		return fmt.Errorf("emit work wake notify: %w", err)
	}

	if coalescer != nil {
		coalescer.mu.Lock()
		for _, ch := range pending {
			coalescer.notified[ch] = struct{}{}
		}
		coalescer.mu.Unlock()
	}
	return nil
}

func filterDistinctChannels(coalescer *txCoalescer, channels []string) []string {
	seen := make(map[string]struct{}, len(channels))
	if coalescer != nil {
		coalescer.mu.Lock()
		for ch := range coalescer.notified {
			seen[ch] = struct{}{}
		}
		coalescer.mu.Unlock()
	}
	pending := make([]string, 0, len(channels))
	for _, ch := range channels {
		if err := ValidateChannel(ch); err != nil {
			continue
		}
		if _, ok := seen[ch]; ok {
			continue
		}
		seen[ch] = struct{}{}
		pending = append(pending, ch)
	}
	sort.Strings(pending)
	return pending
}

// NotifyProjector emits a coalesced push-wake on ChannelProjector.
func NotifyProjector(ctx context.Context, execer Execer) error {
	return Notify(ctx, execer, ChannelProjector)
}

// NotifyReducerDomains emits coalesced push-wakes for reducer work covering the
// provided domains (or all/any lanes when domains is empty).
func NotifyReducerDomains(ctx context.Context, execer Execer, domains ...string) error {
	return Notify(ctx, execer, ReducerNotifyChannels(domains...)...)
}
