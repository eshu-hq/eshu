// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package eol

import (
	"testing"
	"time"
)

func TestClassifyOSEOL(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)

	cases := []struct {
		name     string
		platName string
		platVer  string
		want     string
		wantDate string
	}{
		{"Amazon Linux 2 is EOL after 2026-06-30", "Amazon Linux", "2", StatusEOL, "2026-06-30"},
		{"Amazon Linux 2023 is supported", "Amazon Linux", "2023.4", StatusSupported, "2029-06-30"},
		{"Ubuntu 20.04 is EOL", "Ubuntu", "20.04.6", StatusEOL, "2025-05-31"},
		{"Ubuntu 22.04 is support-ending within 180 days", "Ubuntu", "22.04", StatusSupportEnding, "2027-04-01"},
		{"Ubuntu 24.04 is supported", "Ubuntu", "24.04", StatusSupported, "2029-05-31"},
		{"CentOS 7 is EOL", "CentOS Linux", "7.9", StatusEOL, "2024-06-30"},
		{"RHEL 9 is supported", "Red Hat Enterprise Linux", "9.3", StatusSupported, "2032-05-31"},
		{"Windows Server 2012 R2 is EOL", "Microsoft Windows Server 2012 R2 Standard", "6.3.9600", StatusEOL, "2023-10-10"},
		{"Windows Server 2022 is supported", "Microsoft Windows Server 2022 Datacenter", "10.0.20348", StatusSupported, "2031-10-14"},
		{"Ubuntu 20.04 LTS strips whitespace suffix", "Ubuntu", "20.04 LTS", StatusEOL, "2025-05-31"},
		{"Amazon Linux 2 (Karoo) strips parenthetical suffix", "Amazon Linux", "2 (Karoo)", StatusEOL, "2026-06-30"},
		{"CentOS 7 (Core) strips parenthetical suffix", "CentOS Linux", "7 (Core)", StatusEOL, "2024-06-30"},
		{"Debian 10 (buster) strips parenthetical suffix", "Debian GNU/Linux", "10 (buster)", StatusEOL, "2024-06-30"},
		{"Amazon Linux 1 2017.09 is EOL", "Amazon Linux AMI", "2017.09", StatusEOL, "2023-12-31"},
		{"Amazon Linux 1 2015.03 is EOL", "Amazon Linux AMI", "2015.03", StatusEOL, "2023-12-31"},
		{"Amazon Linux 2 with empty version is EOL", "Amazon Linux 2", "", StatusEOL, "2026-06-30"},
		{"Amazon Linux 2023 with empty version is supported", "Amazon Linux 2023", "", StatusSupported, "2029-06-30"},
		{"Unknown distro returns unknown", "CustomOS", "1.0", StatusUnknown, ""},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := Classify(tc.platName, tc.platVer, now)
			if got.Status != tc.want || got.EOLDate != tc.wantDate {
				t.Fatalf("Classify(%q, %q) = %+v, want status=%q date=%q", tc.platName, tc.platVer, got, tc.want, tc.wantDate)
			}
		})
	}
}

func TestMatchesPlatformFilterAndWorstStatus(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	plats := []map[string]any{
		{"platform_name": "Amazon Linux", "platform_version": "2023"},
		{"platform_name": "Ubuntu", "platform_version": "20.04.6"},
	}
	if !MatchesPlatformFilter(plats, "ubuntu", "20.04") {
		t.Fatal("expected ubuntu 20.04 to match 20.04.6")
	}
	if MatchesPlatformFilter(plats, "centos", "7") {
		t.Fatal("centos 7 should not match")
	}
	worst := ClassifyPlatforms(plats, now)
	if worst.Status != StatusEOL || worst.EOLDate != "2025-05-31" {
		t.Fatalf("worst = %+v, want eol 2025-05-31", worst)
	}
}
