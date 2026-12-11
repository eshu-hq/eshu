// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package eol

import (
	"strings"
	"time"
)

const (
	// StatusEOL marks an OS platform version past its end-of-life date.
	StatusEOL = "eol"
	// StatusSupportEnding marks an OS platform version within 180 days of EOL.
	StatusSupportEnding = "support-ending"
	// StatusSupported marks an OS platform version within its support window.
	StatusSupported = "supported"
	// StatusUnknown marks an unrecognized or versionless OS platform.
	StatusUnknown = "unknown"

	supportEndingWindow = 180 * 24 * time.Hour
)

// Assessment is the deterministic OS lifecycle evaluation for one platform.
type Assessment struct {
	Status  string `json:"eol_status"`
	EOLDate string `json:"eol_date,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

type lifecycleEntry struct {
	eolDate string
}

var osLifecycleTable = map[string]map[string]lifecycleEntry{
	"amazon_linux": {
		"1":       {eolDate: "2023-12-31"},
		"2018.03": {eolDate: "2023-12-31"},
		"2":       {eolDate: "2026-06-30"},
		"2023":    {eolDate: "2029-06-30"},
	},
	"ubuntu": {
		"14.04": {eolDate: "2019-04-30"},
		"16.04": {eolDate: "2021-04-30"},
		"18.04": {eolDate: "2023-05-31"},
		"20.04": {eolDate: "2025-05-31"},
		"22.04": {eolDate: "2027-04-01"},
		"24.04": {eolDate: "2029-05-31"},
	},
	"centos": {
		"6": {eolDate: "2020-11-30"},
		"7": {eolDate: "2024-06-30"},
		"8": {eolDate: "2021-12-31"},
	},
	"centos_stream": {
		"8": {eolDate: "2024-05-31"},
		"9": {eolDate: "2027-05-31"},
	},
	"rhel": {
		"6": {eolDate: "2020-11-30"},
		"7": {eolDate: "2024-06-30"},
		"8": {eolDate: "2029-05-31"},
		"9": {eolDate: "2032-05-31"},
	},
	"debian": {
		"9":  {eolDate: "2022-06-30"},
		"10": {eolDate: "2024-06-30"},
		"11": {eolDate: "2026-08-31"},
		"12": {eolDate: "2028-06-10"},
	},
	"rocky": {
		"8": {eolDate: "2029-05-31"},
		"9": {eolDate: "2032-05-31"},
	},
	"almalinux": {
		"8": {eolDate: "2029-05-31"},
		"9": {eolDate: "2032-05-31"},
	},
	"sles": {
		"12": {eolDate: "2024-10-31"},
		"15": {eolDate: "2028-07-31"},
	},
	"windows_server": {
		"2008": {eolDate: "2020-01-14"},
		"2012": {eolDate: "2023-10-10"},
		"2016": {eolDate: "2027-01-12"},
		"2019": {eolDate: "2029-01-09"},
		"2022": {eolDate: "2031-10-14"},
		"2025": {eolDate: "2034-10-10"},
	},
}

// Classify evaluates one OS platform_name + platform_version pair at now.
func Classify(platformName, platformVersion string, now time.Time) Assessment {
	family := normalizeFamily(platformName)
	if family == "" {
		return Assessment{Status: StatusUnknown, Reason: "unrecognized_platform"}
	}
	versions := osLifecycleTable[family]
	key := normalizeCycle(family, platformName, platformVersion)
	entry, ok := versions[key]
	if !ok {
		return Assessment{Status: StatusUnknown, Reason: "unrecognized_version"}
	}
	eolDay, err := time.Parse("2006-01-02", entry.eolDate)
	if err != nil {
		return Assessment{Status: StatusUnknown, Reason: "invalid_catalog_date"}
	}
	checkDay := now.UTC().Truncate(24 * time.Hour)
	if checkDay.After(eolDay) {
		return Assessment{Status: StatusEOL, EOLDate: entry.eolDate, Reason: "past_eol_date"}
	}
	if eolDay.Sub(checkDay) <= supportEndingWindow {
		return Assessment{Status: StatusSupportEnding, EOLDate: entry.eolDate, Reason: "within_180_days_of_eol"}
	}
	return Assessment{Status: StatusSupported, EOLDate: entry.eolDate, Reason: "within_support_window"}
}

// ClassifyPlatforms returns the worst-case OS EOL assessment across a host's
// platform rows (eol > support-ending > supported > unknown).
func ClassifyPlatforms(platforms []map[string]any, now time.Time) Assessment {
	best := Assessment{Status: StatusUnknown}
	bestRank := statusRank(StatusUnknown)
	for _, p := range platforms {
		name, _ := p["platform_name"].(string)
		ver, _ := p["platform_version"].(string)
		cand := Classify(name, ver, now)
		if r := statusRank(cand.Status); r > bestRank {
			best = cand
			bestRank = r
		}
	}
	return best
}

// MatchesPlatformFilter reports whether any platform row on a host satisfies
// optional case-insensitive platform_name and platform_version filters.
func MatchesPlatformFilter(platforms []map[string]any, platformName, platformVersion string) bool {
	wantName := strings.ToLower(strings.TrimSpace(platformName))
	wantVer := strings.ToLower(strings.TrimSpace(platformVersion))
	if wantName == "" && wantVer == "" {
		return true
	}
	for _, p := range platforms {
		gotName := strings.ToLower(strings.TrimSpace(stringVal(p["platform_name"])))
		gotVer := strings.ToLower(strings.TrimSpace(stringVal(p["platform_version"])))
		nameOK := wantName == "" || strings.Contains(gotName, wantName)
		verOK := wantVer == "" || gotVer == wantVer || strings.HasPrefix(gotVer, wantVer+".")
		if nameOK && verOK {
			return true
		}
	}
	return false
}

func stringVal(v any) string {
	s, _ := v.(string)
	return s
}

func statusRank(status string) int {
	switch status {
	case StatusEOL:
		return 3
	case StatusSupportEnding:
		return 2
	case StatusSupported:
		return 1
	default:
		return 0
	}
}

func normalizeFamily(raw string) string {
	lower := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case lower == "":
		return ""
	case strings.Contains(lower, "amazon linux") || lower == "amzn" || strings.HasPrefix(lower, "al2"):
		return "amazon_linux"
	case strings.Contains(lower, "ubuntu"):
		return "ubuntu"
	case strings.Contains(lower, "centos stream"):
		return "centos_stream"
	case strings.Contains(lower, "centos"):
		return "centos"
	case strings.Contains(lower, "red hat") || strings.Contains(lower, "rhel"):
		return "rhel"
	case strings.Contains(lower, "debian"):
		return "debian"
	case strings.Contains(lower, "rocky"):
		return "rocky"
	case strings.Contains(lower, "alma"):
		return "almalinux"
	case strings.Contains(lower, "suse") || strings.Contains(lower, "sles"):
		return "sles"
	case strings.Contains(lower, "windows server"):
		return "windows_server"
	default:
		return ""
	}
}

func normalizeCycle(family, platformName, platformVersion string) string {
	rawVer := strings.ToLower(strings.TrimSpace(platformVersion))
	name := strings.ToLower(strings.TrimSpace(platformName))
	if family == "windows_server" {
		for _, yr := range []string{"2025", "2022", "2019", "2016", "2012", "2008"} {
			if strings.Contains(name, yr) || strings.Contains(rawVer, yr) {
				return yr
			}
		}
		return ""
	}
	ver := rawVer
	if idx := strings.IndexByte(ver, '('); idx >= 0 {
		ver = strings.TrimSpace(ver[:idx])
	}
	if fields := strings.Fields(ver); len(fields) > 0 {
		ver = fields[0]
	}
	if family == "amazon_linux" {
		if strings.HasPrefix(ver, "2023") || strings.Contains(name, "2023") {
			return "2023"
		}
		if isAmazonLinux1Version(ver) {
			return "2018.03"
		}
		if ver == "" && (strings.Contains(name, "al2") || strings.Contains(name, "amazon linux 2")) {
			return "2"
		}
	}
	if ver == "" {
		return ""
	}
	parts := strings.Split(ver, ".")
	if family == "ubuntu" && len(parts) >= 2 {
		return parts[0] + "." + parts[1]
	}
	return parts[0]
}

func isAmazonLinux1Version(ver string) bool {
	if len(ver) < 4 || !strings.HasPrefix(ver, "201") {
		return false
	}
	if ver[3] < '1' || ver[3] > '8' {
		return false
	}
	return len(ver) == 4 || ver[4] == '.' || ver[4] == '-'
}
