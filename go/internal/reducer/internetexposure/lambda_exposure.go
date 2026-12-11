// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package internetexposure

import (
	"strings"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

// LambdaTriggerKind identifies a supported Lambda internet exposure trigger.
type LambdaTriggerKind string

const (
	// LambdaTriggerAPIGatewayREST identifies an API Gateway REST API trigger.
	LambdaTriggerAPIGatewayREST LambdaTriggerKind = "apigw_rest"
	// LambdaTriggerAPIGatewayHTTP identifies an API Gateway v2 HTTP API trigger.
	LambdaTriggerAPIGatewayHTTP LambdaTriggerKind = "apigw_http"
	// LambdaTriggerFunctionURL identifies a Lambda Function URL endpoint.
	LambdaTriggerFunctionURL LambdaTriggerKind = "function_url"
	// LambdaTriggerCloudFront identifies a CloudFront distribution origin.
	LambdaTriggerCloudFront LambdaTriggerKind = "cloudfront"
	// LambdaTriggerALB identifies an ELBv2 ALB target group trigger.
	LambdaTriggerALB LambdaTriggerKind = "alb"
)

// LambdaTrigger describes one observed trigger attached to a Lambda function.
type LambdaTrigger struct {
	Kind                      LambdaTriggerKind
	EndpointType              string // API Gateway endpoint type (EDGE, REGIONAL, PRIVATE)
	AuthType                  string // Function URL auth_type (NONE, AWS_IAM)
	FunctionURL               string
	LBScheme                  string // ELBv2 scheme (internet-facing, internal)
	Enabled                   *bool  // CloudFront enabled flag
	Port                      int
	DisableExecuteAPIEndpoint bool
	ReachabilityPartial       bool
	MetadataIncomplete        bool
}

// LambdaExposureInput holds observed trigger and VPC posture for a Lambda function.
type LambdaExposureInput struct {
	FunctionUID string
	InVPC       bool
	Triggers    []LambdaTrigger
}

// DeriveLambdaExposure derives the standardized ExposureTier and open internet
// ports for a Lambda function across API Gateway REST, API Gateway HTTP v2,
// Function URL, CloudFront, and ALB triggers. Incomplete trigger metadata fails
// closed instead of fabricating public exposure.
func DeriveLambdaExposure(input LambdaExposureInput) ExposureAssessment {
	var bestTier ExposureTier
	var bestReason string
	var ports []int
	sawAmbiguous := false

	for _, trig := range input.Triggers {
		assessment := evaluateLambdaTrigger(trig)
		if assessment.Ambiguous {
			sawAmbiguous = true
			continue
		}
		if HigherExposureTier(bestTier, assessment.Tier) != bestTier {
			bestTier = assessment.Tier
			bestReason = assessment.Reason
		}
		if isExposedTier(assessment.Tier) {
			ports = append(ports, assessment.OpenInternetPorts...)
		}
	}

	if isExposedTier(bestTier) {
		return ExposureAssessment{
			Tier:              bestTier,
			OpenInternetPorts: NormalizeOpenInternetPorts(ports),
			Reason:            bestReason,
		}
	}
	if sawAmbiguous {
		return ExposureAssessment{
			Tier:              "",
			OpenInternetPorts: []int{},
			Reason:            "ambiguous_lambda_trigger_metadata",
			Ambiguous:         true,
		}
	}
	reason := "lambda_no_public_trigger"
	if input.InVPC {
		reason = "lambda_private_vpc_only"
	}
	return ExposureAssessment{
		Tier:              ExposureTierPrivate,
		OpenInternetPorts: []int{},
		Reason:            reason,
	}
}

func evaluateLambdaTrigger(trig LambdaTrigger) ExposureAssessment {
	if trig.MetadataIncomplete {
		return ExposureAssessment{OpenInternetPorts: []int{}, Ambiguous: true}
	}
	switch trig.Kind {
	case LambdaTriggerAPIGatewayREST:
		return evaluateLambdaAPIGWREST(trig)
	case LambdaTriggerAPIGatewayHTTP:
		return evaluateLambdaAPIGWHTTP(trig)
	case LambdaTriggerFunctionURL:
		return evaluateLambdaFunctionURL(trig)
	case LambdaTriggerCloudFront:
		return evaluateLambdaCloudFront(trig)
	case LambdaTriggerALB:
		return evaluateLambdaALB(trig)
	default:
		return ExposureAssessment{OpenInternetPorts: []int{}, Ambiguous: true}
	}
}

func evaluateLambdaAPIGWREST(trig LambdaTrigger) ExposureAssessment {
	epType := strings.ToUpper(strings.TrimSpace(trig.EndpointType))
	switch epType {
	case "PRIVATE":
		return ExposureAssessment{Tier: ExposureTierPrivate, OpenInternetPorts: []int{}, Reason: "apigw_rest_private"}
	case "EDGE", "REGIONAL":
		if trig.DisableExecuteAPIEndpoint {
			return ExposureAssessment{Tier: ExposureTierPrivate, OpenInternetPorts: []int{}, Reason: "apigw_rest_execute_disabled"}
		}
		port := trig.Port
		if port <= 0 {
			port = defaultHTTPSIngressPort
		}
		if trig.ReachabilityPartial {
			return ExposureAssessment{Tier: ExposureTierPublicViaLB, OpenInternetPorts: NormalizeOpenInternetPorts([]int{port}), Reason: "apigw_rest_partial"}
		}
		return ExposureAssessment{Tier: ExposureTierPublicViaLBReachable, OpenInternetPorts: NormalizeOpenInternetPorts([]int{port}), Reason: "apigw_rest_public"}
	default:
		return ExposureAssessment{OpenInternetPorts: []int{}, Ambiguous: true}
	}
}

func evaluateLambdaAPIGWHTTP(trig LambdaTrigger) ExposureAssessment {
	epType := strings.ToUpper(strings.TrimSpace(trig.EndpointType))
	switch epType {
	case "PRIVATE":
		return ExposureAssessment{Tier: ExposureTierPrivate, OpenInternetPorts: []int{}, Reason: "apigw_http_private"}
	case "", "REGIONAL", "EDGE":
	default:
		return ExposureAssessment{OpenInternetPorts: []int{}, Ambiguous: true}
	}
	if trig.DisableExecuteAPIEndpoint {
		return ExposureAssessment{Tier: ExposureTierPrivate, OpenInternetPorts: []int{}, Reason: "apigw_http_private"}
	}
	port := trig.Port
	if port <= 0 {
		port = defaultHTTPSIngressPort
	}
	if trig.ReachabilityPartial {
		return ExposureAssessment{Tier: ExposureTierPublicViaLB, OpenInternetPorts: NormalizeOpenInternetPorts([]int{port}), Reason: "apigw_http_partial"}
	}
	return ExposureAssessment{Tier: ExposureTierPublicViaLBReachable, OpenInternetPorts: NormalizeOpenInternetPorts([]int{port}), Reason: "apigw_http_public"}
}

func evaluateLambdaFunctionURL(trig LambdaTrigger) ExposureAssessment {
	auth := strings.ToUpper(strings.TrimSpace(trig.AuthType))
	switch auth {
	case "NONE":
		port := trig.Port
		if port <= 0 {
			port = defaultHTTPSIngressPort
		}
		if trig.ReachabilityPartial {
			return ExposureAssessment{Tier: ExposureTierPublicViaLB, OpenInternetPorts: NormalizeOpenInternetPorts([]int{port}), Reason: "function_url_partial"}
		}
		return ExposureAssessment{Tier: ExposureTierPublicViaLBReachable, OpenInternetPorts: NormalizeOpenInternetPorts([]int{port}), Reason: "function_url_public_none_auth"}
	case "AWS_IAM":
		return ExposureAssessment{Tier: ExposureTierPrivate, OpenInternetPorts: []int{}, Reason: "function_url_iam_restricted"}
	default:
		return ExposureAssessment{OpenInternetPorts: []int{}, Ambiguous: true}
	}
}

func evaluateLambdaCloudFront(trig LambdaTrigger) ExposureAssessment {
	if trig.Enabled == nil {
		return ExposureAssessment{OpenInternetPorts: []int{}, Ambiguous: true}
	}
	if !*trig.Enabled {
		return ExposureAssessment{Tier: ExposureTierPrivate, OpenInternetPorts: []int{}, Reason: "cloudfront_disabled"}
	}
	port := trig.Port
	if port <= 0 {
		port = defaultHTTPSIngressPort
	}
	if trig.ReachabilityPartial {
		return ExposureAssessment{Tier: ExposureTierPublicViaLB, OpenInternetPorts: NormalizeOpenInternetPorts([]int{port}), Reason: "cloudfront_partial"}
	}
	return ExposureAssessment{Tier: ExposureTierPublicViaLBReachable, OpenInternetPorts: NormalizeOpenInternetPorts([]int{port}), Reason: "cloudfront_public"}
}

func evaluateLambdaALB(trig LambdaTrigger) ExposureAssessment {
	switch strings.ToLower(strings.TrimSpace(trig.LBScheme)) {
	case "internet-facing":
		ports := NormalizeOpenInternetPorts([]int{trig.Port})
		if trig.ReachabilityPartial || len(ports) == 0 {
			return ExposureAssessment{Tier: ExposureTierPublicViaLB, OpenInternetPorts: ports, Reason: "alb_internet_facing_partial"}
		}
		return ExposureAssessment{Tier: ExposureTierPublicViaLBReachable, OpenInternetPorts: ports, Reason: "alb_internet_facing_reachable"}
	case "internal":
		return ExposureAssessment{Tier: ExposureTierPrivate, OpenInternetPorts: []int{}, Reason: "alb_internal_only"}
	default:
		return ExposureAssessment{OpenInternetPorts: []int{}, Ambiguous: true}
	}
}

func extractLambdaFunctionURLMeta(rec indirectResource) (fnURL, authType string, hasURL bool) {
	fnURL = strings.TrimSpace(payloadcore.PayloadString(rec.attrs, "function_url"))
	authType = strings.TrimSpace(payloadcore.PayloadString(rec.attrs, "function_url_auth_type"))
	if authType == "" {
		authType = strings.TrimSpace(payloadcore.PayloadString(rec.attrs, "auth_type"))
	}
	if cfg := payloadcore.PayloadMap(rec.attrs, "function_url_config"); len(cfg) > 0 {
		if fnURL == "" {
			fnURL = strings.TrimSpace(payloadcore.PayloadString(cfg, "function_url"))
		}
		if authType == "" {
			authType = strings.TrimSpace(payloadcore.PayloadString(cfg, "auth_type"))
		}
	}
	return fnURL, authType, fnURL != "" || authType != ""
}

func lambdaInVPC(rec indirectResource) bool {
	if vpcCfg := payloadcore.PayloadMap(rec.attrs, "vpc_config"); len(vpcCfg) > 0 {
		if strings.TrimSpace(payloadcore.PayloadString(vpcCfg, "vpc_id")) != "" {
			return true
		}
	}
	return strings.TrimSpace(payloadcore.PayloadString(rec.attrs, "vpc_id")) != ""
}

func (t *indirectTopology) buildLambdaExposureAssessment(
	uid string,
	cands []indirectEdgeCandidate,
	internalOnly bool,
	unknownLB bool,
) ExposureAssessment {
	rec := t.resourcesByUID[uid]
	var triggers []LambdaTrigger

	seenAPIGW := make(map[string]struct{})
	appendAPIGWTrigger := func(apiUID string, isV2 bool, port int) {
		if _, dup := seenAPIGW[apiUID]; dup {
			return
		}
		seenAPIGW[apiUID] = struct{}{}
		entryRes := t.resourcesByUID[apiUID]
		disabled := payloadBoolAttr(entryRes.attrs, "disable_execute_api_endpoint")
		epTypes := extractAPIGWEndpointTypes(entryRes.attrs)
		if isV2 || entryRes.resourceType == "aws_apigatewayv2_api" {
			if len(epTypes) == 0 {
				triggers = append(triggers, LambdaTrigger{
					Kind:                      LambdaTriggerAPIGatewayHTTP,
					DisableExecuteAPIEndpoint: disabled,
					Port:                      port,
				})
				return
			}
			for _, epType := range epTypes {
				triggers = append(triggers, LambdaTrigger{
					Kind:                      LambdaTriggerAPIGatewayHTTP,
					EndpointType:              epType,
					DisableExecuteAPIEndpoint: disabled,
					Port:                      port,
				})
			}
			return
		}
		if len(epTypes) == 0 {
			triggers = append(triggers, LambdaTrigger{
				Kind:                      LambdaTriggerAPIGatewayREST,
				DisableExecuteAPIEndpoint: disabled,
				Port:                      port,
			})
			return
		}
		for _, epType := range epTypes {
			triggers = append(triggers, LambdaTrigger{
				Kind:                      LambdaTriggerAPIGatewayREST,
				EndpointType:              epType,
				DisableExecuteAPIEndpoint: disabled,
				Port:                      port,
			})
		}
	}

	if fnURL, authType, hasURL := extractLambdaFunctionURLMeta(rec); hasURL {
		triggers = append(triggers, LambdaTrigger{
			Kind:        LambdaTriggerFunctionURL,
			FunctionURL: fnURL,
			AuthType:    authType,
		})
	}
	for _, cand := range cands {
		switch cand.exposureMode {
		case ExposureModeALBTarget, ExposureModeNLBTarget:
			ports := candidatePorts(cand)
			if len(ports) == 0 {
				triggers = append(triggers, LambdaTrigger{
					Kind:     LambdaTriggerALB,
					LBScheme: "internet-facing",
				})
				continue
			}
			for _, p := range ports {
				triggers = append(triggers, LambdaTrigger{
					Kind:     LambdaTriggerALB,
					LBScheme: "internet-facing",
					Port:     p,
				})
			}
		case ExposureModeCloudFrontOrigin:
			var enabledPtr *bool
			if cf, ok := t.cfDistributions[cand.entryPointUID]; ok {
				enabled := cf.enabled
				enabledPtr = &enabled
			}
			triggers = append(triggers, LambdaTrigger{
				Kind:    LambdaTriggerCloudFront,
				Enabled: enabledPtr,
				Port:    cand.port,
			})
		case ExposureModeAPIGWLambda:
			entryRes := t.resourcesByUID[cand.entryPointUID]
			appendAPIGWTrigger(cand.entryPointUID, entryRes.resourceType == "aws_apigatewayv2_api", cand.port)
		}
	}
	// Evaluate all attached REST and HTTP v2 API Gateways (including PRIVATE,
	// execute-disabled, and missing/ambiguous endpoint_types) even when
	// composeAPIGWCandidates suppressed EXPOSED_VIA edge emission.
	for _, link := range t.apigwRestInts {
		if link.targetUID == uid {
			appendAPIGWTrigger(link.apiUID, false, defaultHTTPSIngressPort)
		}
	}
	for _, apiUID := range sortedStringKeys(t.apigwV2Routes) {
		if t.apiGatewayV2TargetsBackend(apiUID, uid) {
			appendAPIGWTrigger(apiUID, true, defaultHTTPSIngressPort)
		}
	}
	if unknownLB {
		triggers = append(triggers, LambdaTrigger{Kind: LambdaTriggerALB})
	} else if internalOnly {
		triggers = append(triggers, LambdaTrigger{Kind: LambdaTriggerALB, LBScheme: "internal"})
	}

	return DeriveLambdaExposure(LambdaExposureInput{
		FunctionUID: uid,
		InVPC:       lambdaInVPC(rec),
		Triggers:    triggers,
	})
}

func (t *indirectTopology) apiGatewayV2TargetsBackend(apiUID, backendUID string) bool {
	for _, routeUID := range t.apigwV2Routes[apiUID] {
		for _, intUID := range t.apigwV2Ints[routeUID] {
			for _, bh := range t.apigwV2Targets[intUID] {
				if bh.backendUID == backendUID {
					return true
				}
			}
		}
	}
	return false
}

func extractAPIGWEndpointTypes(attrs map[string]any) []string {
	if types := payloadcore.ToStringSlice(attrs["endpoint_types"]); len(types) > 0 {
		return types
	}
	if single := strings.TrimSpace(payloadcore.PayloadString(attrs, "endpoint_type")); single != "" {
		return []string{single}
	}
	return nil
}

func payloadBoolAttr(attrs map[string]any, key string) bool {
	if attrs == nil {
		return false
	}
	b, _ := attrs[key].(bool)
	return b
}

func isLambdaResource(res indirectResource) bool {
	return res.resourceType == awsv1.ResourceTypeLambdaFunction
}
