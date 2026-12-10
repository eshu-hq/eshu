// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"fmt"
	"sort"
	"strings"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

// ParsedImageRef holds normalized components of a container image reference.
type ParsedImageRef struct {
	Raw            string
	RegistryHost   string
	RepositoryPath string
	Digest         string
	IsBareLibrary  bool
	IsPrivateECR   bool
	ECRAccountID   string
	ECRRegion      string
}

// CanonicalRepoKey returns "<registry_host>/<repository_path>" when both are
// non-empty.
func (p ParsedImageRef) CanonicalRepoKey() string {
	if p.RegistryHost == "" || p.RepositoryPath == "" {
		return ""
	}
	return p.RegistryHost + "/" + p.RepositoryPath
}

// OCIRepoUID returns "oci-registry://<registry_host>/<repository_path>" when
// both are non-empty.
func (p ParsedImageRef) OCIRepoUID() string {
	key := p.CanonicalRepoKey()
	if key == "" {
		return ""
	}
	return "oci-registry://" + key
}

var explicitThirdPartyHosts = map[string]struct{}{
	"docker.io":            {},
	"index.docker.io":      {},
	"registry-1.docker.io": {},
	"ghcr.io":              {},
	"gcr.io":               {},
	"quay.io":              {},
	"mcr.microsoft.com":    {},
	"registry.k8s.io":      {},
	"k8s.gcr.io":           {},
	"public.ecr.aws":       {},
}

// ExpectedECRRegistryHost returns the canonical private ECR registry host for
// one AWS account and region.
func ExpectedECRRegistryHost(accountID, region string) string {
	acct := strings.ToLower(strings.TrimSpace(accountID))
	reg := strings.ToLower(strings.TrimSpace(region))
	if acct == "" || reg == "" {
		return ""
	}
	return fmt.Sprintf("%s.dkr.ecr.%s.amazonaws.com", acct, reg)
}

// ParseImageRef parses an image URI or oci-registry:// URI into normalized
// registry host, repository path, and optional digest components.
func ParseImageRef(raw string) ParsedImageRef {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ParsedImageRef{}
	}
	cleaned := strings.TrimPrefix(trimmed, "oci-registry://")
	cleaned = strings.TrimPrefix(cleaned, "oci-descriptor://")
	cleaned = strings.TrimPrefix(cleaned, "https://")
	cleaned = strings.TrimPrefix(cleaned, "http://")

	out := ParsedImageRef{Raw: trimmed}
	if atIdx := strings.Index(cleaned, "@"); atIdx >= 0 {
		out.Digest = strings.TrimSpace(cleaned[atIdx+1:])
		cleaned = cleaned[:atIdx]
	}

	slashIdx := strings.Index(cleaned, "/")
	if slashIdx <= 0 {
		out.IsBareLibrary = true
		return out
	}

	firstSeg := strings.ToLower(strings.TrimSpace(cleaned[:slashIdx]))
	rest := strings.TrimSpace(cleaned[slashIdx+1:])
	if !strings.Contains(firstSeg, ".") && !strings.Contains(firstSeg, ":") && firstSeg != "localhost" {
		out.IsBareLibrary = true
		return out
	}

	// Strip tag from the repository path (last ':' after the last '/').
	lastSlash := strings.LastIndex(rest, "/")
	if colonIdx := strings.LastIndex(rest, ":"); colonIdx > lastSlash {
		rest = rest[:colonIdx]
	}
	rest = strings.Trim(rest, "/")
	if rest == "" {
		return out
	}

	out.RegistryHost = firstSeg
	out.RepositoryPath = rest
	if acct, reg, ok := parsePrivateECRHost(firstSeg); ok {
		out.IsPrivateECR = true
		out.ECRAccountID = acct
		out.ECRRegion = reg
	}
	return out
}

// IsThirdPartyHost reports whether host is an explicitly rejected third-party
// or public registry host (docker.io, ghcr.io, gcr.io, *.pkg.dev, quay.io,
// mcr.microsoft.com, registry.k8s.io, public.ecr.aws, etc.).
func IsThirdPartyHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return true
	}
	if _, ok := explicitThirdPartyHosts[h]; ok {
		return true
	}
	if strings.HasSuffix(h, ".pkg.dev") || strings.HasSuffix(h, ".gcr.io") {
		return true
	}
	return false
}

// IsAllowedPrivateECRImage enforces the third-party & cross-account negative
// guard: returns true ONLY when raw parses to a non-bare, non-third-party
// private ECR image whose registry host equals
// "<account_id>.dkr.ecr.<region>.amazonaws.com".
func IsAllowedPrivateECRImage(raw, expectedAccountID, expectedRegion string) (ParsedImageRef, bool) {
	parsed := ParseImageRef(raw)
	if parsed.IsBareLibrary || parsed.RegistryHost == "" || parsed.RepositoryPath == "" {
		return parsed, false
	}
	if IsThirdPartyHost(parsed.RegistryHost) {
		return parsed, false
	}
	expectedHost := ExpectedECRRegistryHost(expectedAccountID, expectedRegion)
	if expectedHost == "" {
		return parsed, false
	}
	if parsed.RegistryHost != expectedHost {
		return parsed, false
	}
	return parsed, true
}

func parsePrivateECRHost(host string) (accountID, region string, ok bool) {
	// Format: <12-digit-or-account>.dkr.ecr.<region>.amazonaws.com
	const mid = ".dkr.ecr."
	const suffix = ".amazonaws.com"
	if !strings.HasSuffix(host, suffix) {
		return "", "", false
	}
	withoutSuffix := strings.TrimSuffix(host, suffix)
	idx := strings.Index(withoutSuffix, mid)
	if idx <= 0 {
		return "", "", false
	}
	acct := withoutSuffix[:idx]
	reg := withoutSuffix[idx+len(mid):]
	if acct == "" || reg == "" || strings.Contains(acct, ".") || strings.Contains(reg, ".") {
		return "", "", false
	}
	return acct, reg, true
}

// ExtractTargetResources decodes aws_resource fact envelopes and extracts all
// ECR repositories (aws_ecr_repository) and Lambda functions
// (aws_lambda_function / lambda.function), quarantining malformed resource
// envelopes per-fact so one bad payload never stalls the scope.
func ExtractTargetResources(envelopes []facts.Envelope) ([]TargetResource, []factdecode.QuarantinedFact, error) {
	var targets []TargetResource
	var quarantined []factdecode.QuarantinedFact
	seenUID := make(map[string]struct{})

	for _, env := range envelopes {
		if env.FactKind != cloud.AWSResourceFactKind || env.IsTombstone {
			continue
		}
		res, err := schemadecode.DecodeAWSResource(env)
		if err != nil {
			q, ok, fatal := factdecode.PartitionDecodeFailures(env, err)
			if fatal != nil {
				return nil, nil, fatal
			}
			if ok {
				quarantined = append(quarantined, q)
			}
			continue
		}

		canonicalType, ok := canonicalTargetResourceType(res.ResourceType)
		if !ok {
			continue
		}

		arn := ""
		if res.ARN != nil {
			arn = strings.TrimSpace(*res.ARN)
		}
		resourceID := strings.TrimSpace(res.ResourceID)
		if resourceID == "" {
			resourceID = arn
		}
		if resourceID == "" {
			continue
		}

		uid := cloudjoin.CloudResourceUID(res.AccountID, res.Region, res.ResourceType, resourceID)
		if _, dup := seenUID[uid]; dup {
			continue
		}
		seenUID[uid] = struct{}{}

		name := ""
		if res.Name != nil {
			name = strings.TrimSpace(*res.Name)
		}
		host := ExpectedECRRegistryHost(res.AccountID, res.Region)

		target := TargetResource{
			UID:          uid,
			AccountID:    strings.TrimSpace(res.AccountID),
			Region:       strings.TrimSpace(res.Region),
			ResourceType: canonicalType,
			ARN:          arn,
			ResourceID:   resourceID,
			Name:         name,
			RegistryHost: host,
		}

		switch canonicalType {
		case ResourceTypeECRRepository:
			populateECRTarget(&target, res)
		case ResourceTypeLambdaFunction:
			if err := populateLambdaTarget(&target, res); err != nil {
				q, ok, fatal := factdecode.PartitionDecodeFailures(env, err)
				if fatal != nil {
					return nil, nil, fatal
				}
				if ok {
					quarantined = append(quarantined, q)
				}
				continue
			}
		}

		targets = append(targets, target)
	}

	sort.Slice(targets, func(i, j int) bool {
		if targets[i].ResourceType != targets[j].ResourceType {
			return targets[i].ResourceType < targets[j].ResourceType
		}
		return targets[i].UID < targets[j].UID
	})
	return targets, quarantined, nil
}

func canonicalTargetResourceType(raw string) (string, bool) {
	switch strings.TrimSpace(raw) {
	case ResourceTypeECRRepository:
		return ResourceTypeECRRepository, true
	case ResourceTypeLambdaFunction, "lambda.function":
		return ResourceTypeLambdaFunction, true
	default:
		return "", false
	}
}

func populateECRTarget(target *TargetResource, res awsv1.Resource) {
	repoName := target.Name
	if uri, ok := res.Attributes["repository_uri"].(string); ok && strings.TrimSpace(uri) != "" {
		parsed := ParseImageRef(uri)
		if repoName == "" && parsed.RepositoryPath != "" {
			repoName = parsed.RepositoryPath
		}
	}
	if repoName == "" && target.ARN != "" {
		if idx := strings.Index(target.ARN, ":repository/"); idx >= 0 {
			repoName = strings.TrimSpace(target.ARN[idx+len(":repository/"):])
		}
	}
	repoName = strings.Trim(repoName, "/")
	target.ECRRepoName = repoName
	if target.Name == "" {
		target.Name = repoName
	}
	if target.RegistryHost != "" && repoName != "" {
		target.ECRRepoKey = target.RegistryHost + "/" + repoName
		target.OCIRepoUID = "oci-registry://" + target.ECRRepoKey
	}
}

func populateLambdaTarget(target *TargetResource, res awsv1.Resource) error {
	if target.Name == "" && target.ARN != "" {
		if idx := strings.Index(target.ARN, ":function:"); idx >= 0 {
			fn := strings.TrimSpace(target.ARN[idx+len(":function:"):])
			if colon := strings.Index(fn, ":"); colon >= 0 {
				fn = fn[:colon]
			}
			target.Name = fn
		}
	}
	attrs, err := awsv1.DecodeResourceLambdaFunctionImageAttributes(res)
	if err != nil {
		return err
	}
	target.ImageURI = strings.TrimSpace(attrs.ImageURI)
	target.ResolvedImageURI = strings.TrimSpace(attrs.ResolvedImageURI)

	rawRef := target.ResolvedImageURI
	if rawRef == "" {
		rawRef = target.ImageURI
	}
	if rawRef != "" {
		parsed, allowed := IsAllowedPrivateECRImage(rawRef, target.AccountID, target.Region)
		if !allowed {
			target.ImageRejected = true
		} else {
			cp := parsed
			target.ParsedLambdaECR = &cp
		}
	}
	// Also validate ImageURI if both were provided and ResolvedImageURI passed,
	// so a third-party ImageURI never slips past the negative guard.
	if target.ImageURI != "" && !target.ImageRejected {
		if _, allowed := IsAllowedPrivateECRImage(target.ImageURI, target.AccountID, target.Region); !allowed {
			target.ImageRejected = true
			target.ParsedLambdaECR = nil
		}
	}
	return nil
}

// BuildGraphEvidenceRequest builds the deduplicated, sorted bounded lookup
// request plus private ECR registry hosts and canonical ECR repository keys
// for all extracted ECR and Lambda targets.
func BuildGraphEvidenceRequest(targets []TargetResource) (GraphEvidenceRequest, []string, []string) {
	var (
		ociUIDs        []string
		lambdaUIDs     []string
		resourceUIDs   []string
		ecrIaCNames    []string
		lambdaIaCNames []string
		hosts          []string
		ecrRepoKeys    []string
	)
	var req GraphEvidenceRequest
	for _, t := range targets {
		resourceUIDs = append(resourceUIDs, t.UID)
		switch t.ResourceType {
		case ResourceTypeECRRepository:
			if t.OCIRepoUID != "" {
				ociUIDs = append(ociUIDs, t.OCIRepoUID)
			}
			if t.ECRRepoKey != "" {
				ecrRepoKeys = append(ecrRepoKeys, t.ECRRepoKey)
				if t.RegistryHost != "" {
					hosts = append(hosts, t.RegistryHost)
				}
			}
			if t.Name != "" {
				ecrIaCNames = append(ecrIaCNames, t.Name)
			}
			if t.ECRRepoName != "" {
				ecrIaCNames = append(ecrIaCNames, t.ECRRepoName)
			}
		case ResourceTypeLambdaFunction:
			lambdaUIDs = append(lambdaUIDs, t.UID)
			if t.Name != "" {
				lambdaIaCNames = append(lambdaIaCNames, t.Name)
			}
			if t.ParsedLambdaECR != nil && !t.ImageRejected {
				if uid := t.ParsedLambdaECR.OCIRepoUID(); uid != "" {
					ociUIDs = append(ociUIDs, uid)
				}
				if key := t.ParsedLambdaECR.CanonicalRepoKey(); key != "" {
					ecrRepoKeys = append(ecrRepoKeys, key)
					if t.ParsedLambdaECR.RegistryHost != "" {
						hosts = append(hosts, t.ParsedLambdaECR.RegistryHost)
					}
				}
			}
		}
	}

	req.OCIRepoUIDs = uniqueSortedStrings(ociUIDs)
	req.LambdaUIDs = uniqueSortedStrings(lambdaUIDs)
	req.ResourceUIDs = uniqueSortedStrings(resourceUIDs)
	req.ECRIaCMatchNames = uniqueSortedStrings(ecrIaCNames)
	req.LambdaIaCMatchNames = uniqueSortedStrings(lambdaIaCNames)
	return req, uniqueSortedStrings(hosts), uniqueSortedStrings(ecrRepoKeys)
}

func uniqueSortedStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, v := range values {
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	sort.Strings(out)
	return out
}
