// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

func TestReaderMemberDirectAddressCheckRejectsServiceAddress(t *testing.T) {
	actual := "10.2.0.11" // Server reports its own accepted-connection address.
	direct := []net.IP{net.ParseIP(actual)}
	service := []net.IP{net.ParseIP("10.96.0.80")}
	if !addressMatches(actual, direct) || addressMatches(actual, service) {
		t.Fatal("direct address check did not distinguish member from Service VIP")
	}
}

func TestLoadConfigReaderMembersAreCredentialFreeAndBounded(t *testing.T) {
	writer := "postgres://proof:secret@writer/eshu"
	reader := "postgres://proof:secret@reader-service/eshu?sslmode=disable"
	for _, tc := range []struct {
		name, inventory string
		valid           bool
		wantMembers     int
		wantLastID      string
	}{
		{"two physical members", `[{"id":"a","host":"reader-a","port":5432},{"id":"b","host":"reader-b","port":5432}]`, true, 2, "b"},
		{"duplicate ID", `[{"id":"a","host":"reader-a","port":5432},{"id":"a","host":"reader-b","port":5432}]`, false, 0, ""},
		{"duplicate endpoint", `[{"id":"a","host":"reader-a","port":5432},{"id":"b","host":"reader-a","port":5432}]`, false, 0, ""},
		{"credentials", `[{"id":"a","host":"proof:secret@reader-a","port":5432}]`, false, 0, ""},
		{"single member", `[{"id":"a","host":"reader-a","port":5432}]`, true, 1, "a"},
		{"empty inventory", `[]`, false, 0, ""},
		{"insufficient budget", `[{"id":"a","host":"reader-a","port":5432},{"id":"b","host":"reader-b","port":5432},{"id":"c","host":"reader-c","port":5432},{"id":"d","host":"reader-d","port":5432}]`, false, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := LoadConfig(func(key string) string {
				switch key {
				case "ESHU_POSTGRES_DSN":
					return writer
				case "ESHU_POSTGRES_READ_DSN":
					return reader
				case "ESHU_POSTGRES_READ_MEMBERS":
					return tc.inventory
				default:
					return ""
				}
			})
			if (err == nil) != tc.valid {
				t.Fatalf("LoadConfig error=%v, valid=%t", err, tc.valid)
			}
			if err != nil && strings.Contains(err.Error(), "secret") {
				t.Fatalf("credential leaked: %v", err)
			}
			if tc.valid && (len(cfg.ReadMembers) != tc.wantMembers || cfg.ReadMembers[0].ID != "a" || cfg.ReadMembers[len(cfg.ReadMembers)-1].ID != tc.wantLastID || cfg.ReadMaxOpenConns+cfg.WriterMaxOpenConns != 30) {
				t.Fatalf("member config or pool cap: %+v", cfg)
			}
		})
	}
}

func TestLoadConfigReaderMembersIPv6Hosts(t *testing.T) {
	for _, tc := range []struct {
		name, inventory string
		valid           bool
	}{
		{"IPv4 and DNS", `[{"id":"a","host":"127.0.0.1","port":5432},{"id":"b","host":"reader-b","port":5432}]`, true},
		{"bare IPv6", `[{"id":"a","host":"::1","port":5432},{"id":"b","host":"2001:db8::2","port":5432}]`, true},
		{"scoped IPv6", `[{"id":"a","host":"fe80::1%eth0","port":5432},{"id":"b","host":"2001:db8::2","port":5432}]`, true},
		{"bracketed IPv6", `[{"id":"a","host":"[::1]","port":5432},{"id":"b","host":"2001:db8::2","port":5432}]`, false},
		{"host and port", `[{"id":"a","host":"reader-a:5432","port":5432},{"id":"b","host":"2001:db8::2","port":5432}]`, false},
		{"duplicate IPv6 spelling", `[{"id":"a","host":"2001:0db8::2","port":5432},{"id":"b","host":"2001:db8::2","port":5432}]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadConfig(func(key string) string {
				switch key {
				case "ESHU_POSTGRES_DSN":
					return "postgres://proof:secret@writer/eshu"
				case "ESHU_POSTGRES_READ_DSN":
					return "postgres://proof:secret@reader-service/eshu?sslmode=disable"
				case "ESHU_POSTGRES_READ_MEMBERS":
					return tc.inventory
				default:
					return ""
				}
			})
			if (err == nil) != tc.valid {
				t.Fatalf("LoadConfig error=%v, valid=%t", err, tc.valid)
			}
		})
	}
}

func TestLoadConfigReaderMembersRejectAmbiguousTransport(t *testing.T) {
	inventory := `[{"id":"a","host":"reader-a","port":5432},{"id":"b","host":"reader-b","port":5432}]`
	for _, readDSN := range []string{
		"host=reader-service user=proof dbname=eshu sslmode=prefer",
		"host=reader-a,reader-b user=proof dbname=eshu sslmode=disable",
		"host=writer user=proof dbname=eshu sslmode=disable",
	} {
		t.Run(readDSN, func(t *testing.T) {
			_, err := LoadConfig(func(key string) string {
				switch key {
				case "ESHU_POSTGRES_DSN":
					return "host=writer user=proof dbname=eshu sslmode=disable"
				case "ESHU_POSTGRES_READ_DSN":
					return readDSN
				case "ESHU_POSTGRES_READ_MEMBERS":
					return inventory
				default:
					return ""
				}
			})
			if err == nil {
				t.Fatal("ambiguous fleet transport was accepted")
			}
		})
	}
}

func TestReaderMembersRejectPrimaryAsStandby(t *testing.T) {
	writer := os.Getenv("ESHU_READER_TEST_WRITER_DSN")
	reader := os.Getenv("ESHU_READER_TEST_READER_DSN")
	if writer == "" || reader == "" {
		t.Skip("owned primary and physical standby not configured")
	}
	primary, err := parsePhysicalEndpoint(writer)
	if err != nil {
		t.Fatal(err)
	}
	standby, err := parsePhysicalEndpoint(reader)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(func(key string) string {
		switch key {
		case "ESHU_POSTGRES_DSN":
			return writer
		case "ESHU_POSTGRES_READ_DSN":
			return reader
		default:
			return ""
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg.ReadMembers = []ReaderMember{{ID: "standby", Host: standby.Host, Port: standby.Port}, {ID: "wrong", Host: primary.Host, Port: primary.Port}}
	// Open requires four idle connections per member. Assigning members after
	// LoadConfig skips the fleet pool split, so give the pool that budget here.
	cfg.ReadMaxOpenConns = 8
	cfg.ReadMaxIdleConns = 8
	declareFixtureSnapshotExport(t, &cfg)
	access, err := Open(context.Background(), cfg, nil)
	if access != nil {
		_ = access.Close()
	}
	if !errors.Is(err, ErrWrongTopology) {
		t.Fatalf("primary member error=%v, want wrong topology", err)
	}
}

// openFleetRegressionAccess uses only an explicitly owned primary and two
// standbys. It does not create or mutate database state.
func openFleetRegressionAccess(t *testing.T, replayTimeout time.Duration) *Access {
	t.Helper()
	return openFleetAccess(t, replayTimeout, 8)
}

// openFleetAccess is openFleetRegressionAccess with an explicit aggregate
// reader connection cap.
func openFleetAccess(t *testing.T, replayTimeout time.Duration, maxConns int) *Access {
	t.Helper()
	writer := os.Getenv("ESHU_READER_TEST_WRITER_DSN")
	first := os.Getenv("ESHU_READER_TEST_READER_DSN")
	second := os.Getenv("ESHU_READER_TEST_SECOND_READER_DSN")
	if writer == "" || first == "" || second == "" {
		t.Skip("owned primary and two physical standbys not configured")
	}
	firstEndpoint, err := parsePhysicalEndpoint(first)
	if err != nil {
		t.Fatal(err)
	}
	secondEndpoint, err := parsePhysicalEndpoint(second)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(func(key string) string {
		switch key {
		case "ESHU_POSTGRES_DSN":
			return writer
		case "ESHU_POSTGRES_READ_DSN":
			return first
		default:
			return ""
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg.ReadMembers = []ReaderMember{
		{ID: "a", Host: firstEndpoint.Host, Port: firstEndpoint.Port},
		{ID: "b", Host: secondEndpoint.Host, Port: secondEndpoint.Port},
	}
	cfg.ReadMaxOpenConns = maxConns
	cfg.ReadMaxIdleConns = maxConns
	cfg.ReplayTimeout = replayTimeout
	declareFixtureSnapshotExport(t, &cfg)
	access, err := Open(context.Background(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := access.Close(); err != nil {
			t.Error(err)
		}
	})
	return access
}

func TestReaderMembersPingRequiresFrozenMemberIdentity(t *testing.T) {
	access := openFleetRegressionAccess(t, 400*time.Millisecond)
	if err := access.Ping(context.Background()); err != nil {
		t.Fatalf("healthy fleet ping: %v", err)
	}
	// Requalification is disabled to model replacements the process cannot
	// reverify; a verifiable same-cluster restart refreshes the pinning
	// instead (TestFleetRequalifiesRestartedMember).
	for i := range access.readerMembers {
		access.readerMembers[i].dial = nil
	}
	access.readerMembers[0].identity.Store(&memberIdentity{incarnation: "replaced"})
	if err := access.Ping(context.Background()); err != nil {
		t.Fatalf("one qualified member should keep readiness: %v", err)
	}
	access.readerMembers[1].identity.Store(&memberIdentity{incarnation: "replaced"})
	if err := access.Ping(context.Background()); err == nil {
		t.Fatal("readiness accepted two members that no longer match frozen identity")
	}
}

func TestMemberOrderCounterWrapKeepsIndexesInBounds(t *testing.T) {
	access := &Access{readerMembers: []physicalReaderMember{
		{maxOpen: 4}, {maxOpen: 4}, {maxOpen: 4},
	}}
	access.nextReader.Store(^uint64(0))
	order := access.memberOrder(4)
	if len(order) != 3 || order[0] != 0 || order[1] != 1 || order[2] != 2 {
		t.Fatalf("member order after counter wrap = %v, want [0 1 2]", order)
	}
}
