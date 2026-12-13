// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"fmt"
	"net/url"
	"strconv"

	"github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
)

// Route selects the internal HTTP request for the advisory parity and
// migration 497 supply-chain read-model tools. It reports handled only for the
// five tools owned by this package and returns an error when an explicitly
// supplied typed parameter (such as kev) fails validation.
func Route(toolName string, args routecontract.Arguments) (routecontract.Request, bool, error) {
	switch toolName {
	case "list_advisories":
		req, err := advisoriesRequest(args)
		return req, true, err
	case "get_vulnerability_detail":
		return vulnerabilityDetailRequest(args), true, nil
	case "list_sbom_components":
		return sbomComponentsRequest(args), true, nil
	case "list_code_scanning_alerts":
		return codeScanningAlertsRequest(args), true, nil
	case "list_secret_scanning_alerts":
		return secretScanningAlertsRequest(args), true, nil
	default:
		return routecontract.Request{}, false, nil
	}
}

func advisoriesRequest(args routecontract.Arguments) (routecontract.Request, error) {
	query := map[string]string{
		"after_advisory_key": args.String("after_advisory_key"),
		"ecosystem":          args.String("ecosystem"),
		"limit":              strconv.Itoa(args.IntOr("limit", 50)),
		"q":                  args.String("q"),
		"severity":           args.String("severity"),
	}
	encoded, err := optionalBool(args, "kev")
	if err != nil {
		return routecontract.Request{}, err
	}
	if encoded != "" {
		query["kev"] = encoded
	}
	if encoded := optionalFloat(args, "after_cvss"); encoded != "" {
		query["after_cvss"] = encoded
	}
	return routecontract.Request{
		Method: "GET",
		Path:   "/api/v0/supply-chain/advisories",
		Query:  query,
	}, nil
}

func vulnerabilityDetailRequest(args routecontract.Arguments) routecontract.Request {
	return routecontract.Request{
		Method: "GET",
		Path:   "/api/v0/supply-chain/vulnerabilities/" + url.PathEscape(args.String("advisory_id")),
	}
}

func sbomComponentsRequest(args routecontract.Arguments) routecontract.Request {
	return routecontract.Request{
		Method: "GET",
		Path:   "/api/v0/supply-chain/sbom-components",
		Query: map[string]string{
			"cursor":         args.String("cursor"),
			"ecosystem":      args.String("ecosystem"),
			"license":        args.String("license"),
			"limit":          strconv.Itoa(args.IntOr("limit", 50)),
			"package_name":   args.String("package_name"),
			"purl":           args.String("purl"),
			"repository_id":  args.String("repository_id"),
			"scope_id":       args.String("scope_id"),
			"subject_digest": args.String("subject_digest"),
			"version":        args.String("version"),
			"workload_id":    args.String("workload_id"),
		},
	}
}

func codeScanningAlertsRequest(args routecontract.Arguments) routecontract.Request {
	return routecontract.Request{
		Method: "GET",
		Path:   "/api/v0/supply-chain/code-scanning/alerts",
		Query: map[string]string{
			"cursor":        args.String("cursor"),
			"limit":         strconv.Itoa(args.IntOr("limit", 50)),
			"provider":      args.String("provider"),
			"repository_id": args.String("repository_id"),
			"rule_id":       args.String("rule_id"),
			"scope_id":      args.String("scope_id"),
			"severity":      args.String("severity"),
			"state":         args.String("state"),
		},
	}
}

func secretScanningAlertsRequest(args routecontract.Arguments) routecontract.Request {
	return routecontract.Request{
		Method: "GET",
		Path:   "/api/v0/supply-chain/secret-scanning/alerts",
		Query: map[string]string{
			"cursor":        args.String("cursor"),
			"limit":         strconv.Itoa(args.IntOr("limit", 50)),
			"provider":      args.String("provider"),
			"repository_id": args.String("repository_id"),
			"resolution":    args.String("resolution"),
			"scope_id":      args.String("scope_id"),
			"secret_type":   args.String("secret_type"),
			"state":         args.String("state"),
			"validity":      args.String("validity"),
		},
	}
}

func optionalBool(args routecontract.Arguments, key string) (string, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return "", nil
	}
	v, ok := raw.(bool)
	if !ok {
		return "", fmt.Errorf("%s must be a boolean", key)
	}
	return strconv.FormatBool(v), nil
}

func optionalFloat(args routecontract.Arguments, key string) string {
	raw, ok := args[key]
	if !ok || raw == nil {
		return ""
	}
	switch v := raw.(type) {
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case string:
		return v
	default:
		return ""
	}
}
