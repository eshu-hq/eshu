// api/incidentFleet.ts
// Fleet incident and PagerDuty read-model loaders (#12237):
//   - GET /api/v0/incidents
//   - GET /api/v0/incidents/services
//   - GET /api/v0/incidents/escalation-policies
//   - GET /api/v0/incidents/oncall
// Exact wire contracts in go/internal/query/openapi/paths/evidence/incident_fleet.go.

import type { EshuApiClient, EshuApiRequestOptions } from "./client";
import { EshuEnvelopeError, type EshuTruth } from "./envelope";

export const INCIDENT_FLEET_MIN_QUERY_LEN = 3;
export const INCIDENT_FLEET_DEFAULT_LIMIT = 50;
export const INCIDENT_FLEET_MAX_LIMIT = 200;

export function isIncidentQueryTooShort(raw: string): boolean {
  const trimmed = raw.trim();
  return trimmed.length > 0 && [...trimmed].length < INCIDENT_FLEET_MIN_QUERY_LEN;
}

export interface TriggeringAlertSummary {
  readonly alertId: string;
  readonly status: string;
  readonly severity: string;
  readonly summary: string;
  readonly source: string;
  readonly integrationName: string;
  readonly ruleName: string;
  readonly sanitizedSourceUrl: string;
  readonly createdAt: string;
}

export interface FleetIncidentRow {
  readonly scopeId: string;
  readonly provider: string;
  readonly incidentId: string;
  readonly incidentNumber: string;
  readonly title: string;
  readonly status: string;
  readonly severity: string;
  readonly urgency: string;
  readonly serviceId: string;
  readonly serviceName: string;
  readonly escalationPolicyId: string;
  readonly escalationPolicyName: string;
  readonly teamIds: readonly string[];
  readonly teamNames: readonly string[];
  readonly alertCount: number;
  readonly triggeredByRule: string;
  readonly sanitizedHtmlUrl: string;
  readonly triggeringAlerts: readonly TriggeringAlertSummary[];
  readonly createdAt: string;
  readonly incidentUpdatedAt: string;
  readonly resolvedAt: string;
  readonly observedAt: string;
}

export interface FleetPagerDutyServiceRow {
  readonly serviceId: string;
  readonly scopeId: string;
  readonly entityKind: string;
  readonly provider: string;
  readonly name: string;
  readonly description: string;
  readonly serviceType: string;
  readonly status: string;
  readonly alertCreation: string;
  readonly declaredMatchState: string;
  readonly escalationPolicyId: string;
  readonly escalationPolicyName: string;
  readonly teamIds: readonly string[];
  readonly teamNames: readonly string[];
  readonly sanitizedHtmlUrl: string;
  readonly observedAt: string;
}

export interface FleetEscalationPolicyRow {
  readonly escalationPolicyId: string;
  readonly scopeId: string;
  readonly provider: string;
  readonly name: string;
  readonly description: string;
  readonly numLoops: number | null;
  readonly serviceIds: readonly string[];
  readonly serviceNames: readonly string[];
  readonly teamIds: readonly string[];
  readonly teamNames: readonly string[];
  readonly sanitizedHtmlUrl: string;
  readonly observedAt: string;
}

export interface FleetOnCallResponder {
  readonly userId: string;
  readonly displayName: string;
  readonly escalationLevel: number | null;
  readonly escalationPolicyId: string;
  readonly start: string;
  readonly end: string;
}

export interface FleetOnCallScheduleRow {
  readonly scheduleId: string;
  readonly scopeId: string;
  readonly provider: string;
  readonly name: string;
  readonly description: string;
  readonly timeZone: string;
  readonly escalationPolicyIds: readonly string[];
  readonly currentOnCalls: readonly FleetOnCallResponder[];
  readonly teamIds: readonly string[];
  readonly teamNames: readonly string[];
  readonly sanitizedHtmlUrl: string;
  readonly observedAt: string;
}

export interface IncidentCursorPage<T> {
  readonly rows: readonly T[];
  readonly count: number;
  readonly limit: number;
  readonly truncated: boolean;
  readonly nextCursor: string;
  readonly truth: EshuTruth | null;
}

export interface FleetIncidentsParams {
  readonly q?: string;
  readonly provider?: string;
  readonly status?: string;
  readonly severity?: string;
  readonly urgency?: string;
  readonly serviceId?: string;
  readonly serviceName?: string;
  readonly escalationPolicyId?: string;
  readonly teamId?: string;
  readonly scopeId?: string;
  readonly since?: string;
  readonly until?: string;
  readonly cursor?: string;
  readonly limit?: number;
}

export interface PagerDutyServicesParams {
  readonly q?: string;
  readonly serviceId?: string;
  readonly escalationPolicyId?: string;
  readonly teamId?: string;
  readonly serviceType?: string;
  readonly scopeId?: string;
  readonly cursor?: string;
  readonly limit?: number;
}

export interface EscalationPoliciesParams {
  readonly q?: string;
  readonly serviceId?: string;
  readonly teamId?: string;
  readonly scopeId?: string;
  readonly cursor?: string;
  readonly limit?: number;
}

export interface OnCallSchedulesParams {
  readonly q?: string;
  readonly scheduleId?: string;
  readonly escalationPolicyId?: string;
  readonly serviceId?: string;
  readonly teamId?: string;
  readonly scopeId?: string;
  readonly cursor?: string;
  readonly limit?: number;
}

function asRecord(v: unknown): Record<string, unknown> {
  return v !== null && typeof v === "object" && !Array.isArray(v)
    ? (v as Record<string, unknown>)
    : {};
}

function str(v: unknown): string {
  return typeof v === "string" ? v.trim() : "";
}

function intOrZero(v: unknown): number {
  return typeof v === "number" && Number.isFinite(v) ? Math.trunc(v) : 0;
}

function intOrNull(v: unknown): number | null {
  return typeof v === "number" && Number.isFinite(v) ? Math.trunc(v) : null;
}

function strList(v: unknown): readonly string[] {
  if (!Array.isArray(v)) return [];
  return v.map((item) => str(item)).filter((item) => item.length > 0);
}

function clampLimit(raw: number | undefined): number {
  if (raw === undefined || !Number.isFinite(raw)) return INCIDENT_FLEET_DEFAULT_LIMIT;
  return Math.max(1, Math.min(INCIDENT_FLEET_MAX_LIMIT, Math.trunc(raw)));
}

function setParam(qs: URLSearchParams, key: string, raw: string | undefined): void {
  const value = raw?.trim() ?? "";
  if (value.length > 0) qs.set(key, value);
}

function setMinQueryParam(qs: URLSearchParams, raw: string | undefined): void {
  const value = raw?.trim() ?? "";
  if ([...value].length >= INCIDENT_FLEET_MIN_QUERY_LEN) {
    qs.set("q", value);
  }
}

function extractCursor(data: Record<string, unknown>): string {
  const direct = str(data.next_cursor);
  if (direct.length > 0) return direct;
  const pagination = asRecord(data.pagination);
  return str(pagination.next_cursor);
}

function extractTruncated(data: Record<string, unknown>): boolean {
  if (typeof data.truncated === "boolean") return data.truncated;
  const pagination = asRecord(data.pagination);
  return pagination.has_more === true || extractCursor(data).length > 0;
}

async function fetchPage<T>(
  client: EshuApiClient,
  path: string,
  listKey: string,
  mapRow: (raw: Record<string, unknown>) => T,
  fallbackLimit: number,
  options?: EshuApiRequestOptions,
): Promise<IncidentCursorPage<T>> {
  const env = await client.get<unknown>(path, options);
  if (env.error !== null) {
    throw new EshuEnvelopeError(env.error);
  }
  if (env.data === null || env.data === undefined) {
    throw new Error("Eshu envelope success response is missing data");
  }
  const data = asRecord(env.data);
  const rawList = Array.isArray(data[listKey]) ? (data[listKey] as unknown[]) : [];
  const rows = rawList.map((item) => mapRow(asRecord(item)));
  const limit = intOrNull(data.limit) ?? fallbackLimit;
  const count = intOrNull(data.count) ?? rows.length;
  const truncated = extractTruncated(data);
  const nextCursor = truncated ? extractCursor(data) : "";
  return {
    rows,
    count,
    limit,
    truncated,
    nextCursor,
    truth: env.truth,
  };
}

function mapTriggeringAlert(raw: Record<string, unknown>): TriggeringAlertSummary {
  return {
    alertId: str(raw.alert_id),
    status: str(raw.status),
    severity: str(raw.severity),
    summary: str(raw.summary),
    source: str(raw.source),
    integrationName: str(raw.integration_name),
    ruleName: str(raw.rule_name),
    sanitizedSourceUrl: str(raw.sanitized_source_url),
    createdAt: str(raw.created_at),
  };
}

function mapIncident(raw: Record<string, unknown>): FleetIncidentRow {
  const alertsRaw = Array.isArray(raw.triggering_alerts)
    ? (raw.triggering_alerts as unknown[])
    : [];
  return {
    scopeId: str(raw.scope_id),
    provider: str(raw.provider) || "pagerduty",
    incidentId: str(raw.incident_id),
    incidentNumber: str(raw.incident_number),
    title: str(raw.title) || str(raw.incident_id) || "Untitled incident",
    status: str(raw.status) || "unknown",
    severity: str(raw.severity),
    urgency: str(raw.urgency),
    serviceId: str(raw.service_id),
    serviceName: str(raw.service_name),
    escalationPolicyId: str(raw.escalation_policy_id),
    escalationPolicyName: str(raw.escalation_policy_name),
    teamIds: strList(raw.team_ids),
    teamNames: strList(raw.team_names),
    alertCount: intOrZero(raw.alert_count),
    triggeredByRule: str(raw.triggered_by_rule),
    sanitizedHtmlUrl: str(raw.sanitized_html_url),
    triggeringAlerts: alertsRaw.map((item) => mapTriggeringAlert(asRecord(item))),
    createdAt: str(raw.created_at),
    incidentUpdatedAt: str(raw.incident_updated_at),
    resolvedAt: str(raw.resolved_at),
    observedAt: str(raw.observed_at),
  };
}

function mapService(raw: Record<string, unknown>): FleetPagerDutyServiceRow {
  return {
    serviceId: str(raw.service_id),
    scopeId: str(raw.scope_id),
    entityKind: str(raw.entity_kind) || "service",
    provider: str(raw.provider) || "pagerduty",
    name: str(raw.name) || str(raw.service_id),
    description: str(raw.description),
    serviceType: str(raw.service_type),
    status: str(raw.status),
    alertCreation: str(raw.alert_creation),
    declaredMatchState: str(raw.declared_match_state),
    escalationPolicyId: str(raw.escalation_policy_id),
    escalationPolicyName: str(raw.escalation_policy_name),
    teamIds: strList(raw.team_ids),
    teamNames: strList(raw.team_names),
    sanitizedHtmlUrl: str(raw.sanitized_html_url),
    observedAt: str(raw.observed_at),
  };
}

function mapEscalationPolicy(raw: Record<string, unknown>): FleetEscalationPolicyRow {
  return {
    escalationPolicyId: str(raw.escalation_policy_id),
    scopeId: str(raw.scope_id),
    provider: str(raw.provider) || "pagerduty",
    name: str(raw.name) || str(raw.escalation_policy_id),
    description: str(raw.description),
    numLoops: intOrNull(raw.num_loops),
    serviceIds: strList(raw.service_ids),
    serviceNames: strList(raw.service_names),
    teamIds: strList(raw.team_ids),
    teamNames: strList(raw.team_names),
    sanitizedHtmlUrl: str(raw.sanitized_html_url),
    observedAt: str(raw.observed_at),
  };
}

function mapOnCallResponder(raw: Record<string, unknown>): FleetOnCallResponder {
  return {
    userId: str(raw.user_id),
    displayName: str(raw.display_name) || str(raw.user_id) || "Unknown responder",
    escalationLevel: intOrNull(raw.escalation_level),
    escalationPolicyId: str(raw.escalation_policy_id),
    start: str(raw.start),
    end: str(raw.end),
  };
}

function mapOnCallSchedule(raw: Record<string, unknown>): FleetOnCallScheduleRow {
  const onCallsRaw = Array.isArray(raw.current_on_calls) ? (raw.current_on_calls as unknown[]) : [];
  return {
    scheduleId: str(raw.schedule_id),
    scopeId: str(raw.scope_id),
    provider: str(raw.provider) || "pagerduty",
    name: str(raw.name) || str(raw.schedule_id),
    description: str(raw.description),
    timeZone: str(raw.time_zone),
    escalationPolicyIds: strList(raw.escalation_policy_ids),
    currentOnCalls: onCallsRaw.map((item) => mapOnCallResponder(asRecord(item))),
    teamIds: strList(raw.team_ids),
    teamNames: strList(raw.team_names),
    sanitizedHtmlUrl: str(raw.sanitized_html_url),
    observedAt: str(raw.observed_at),
  };
}

export function loadFleetIncidents(
  client: EshuApiClient,
  params: FleetIncidentsParams = {},
  options?: EshuApiRequestOptions,
): Promise<IncidentCursorPage<FleetIncidentRow>> {
  const limit = clampLimit(params.limit);
  const qs = new URLSearchParams({ limit: String(limit) });
  setMinQueryParam(qs, params.q);
  setParam(qs, "provider", params.provider);
  setParam(qs, "status", params.status);
  setParam(qs, "severity", params.severity);
  setParam(qs, "urgency", params.urgency);
  setParam(qs, "service_id", params.serviceId);
  setParam(qs, "service_name", params.serviceName);
  setParam(qs, "escalation_policy_id", params.escalationPolicyId);
  setParam(qs, "team_id", params.teamId);
  setParam(qs, "scope_id", params.scopeId);
  setParam(qs, "since", params.since);
  setParam(qs, "until", params.until);
  setParam(qs, "cursor", params.cursor);
  return fetchPage(
    client,
    `/api/v0/incidents?${qs.toString()}`,
    "incidents",
    mapIncident,
    limit,
    options,
  );
}

export function loadPagerDutyServices(
  client: EshuApiClient,
  params: PagerDutyServicesParams = {},
  options?: EshuApiRequestOptions,
): Promise<IncidentCursorPage<FleetPagerDutyServiceRow>> {
  const limit = clampLimit(params.limit);
  const qs = new URLSearchParams({ limit: String(limit) });
  setMinQueryParam(qs, params.q);
  setParam(qs, "service_id", params.serviceId);
  setParam(qs, "escalation_policy_id", params.escalationPolicyId);
  setParam(qs, "team_id", params.teamId);
  setParam(qs, "service_type", params.serviceType);
  setParam(qs, "scope_id", params.scopeId);
  setParam(qs, "cursor", params.cursor);
  return fetchPage(
    client,
    `/api/v0/incidents/services?${qs.toString()}`,
    "services",
    mapService,
    limit,
    options,
  );
}

export function loadEscalationPolicies(
  client: EshuApiClient,
  params: EscalationPoliciesParams = {},
  options?: EshuApiRequestOptions,
): Promise<IncidentCursorPage<FleetEscalationPolicyRow>> {
  const limit = clampLimit(params.limit);
  const qs = new URLSearchParams({ limit: String(limit) });
  setMinQueryParam(qs, params.q);
  setParam(qs, "service_id", params.serviceId);
  setParam(qs, "team_id", params.teamId);
  setParam(qs, "scope_id", params.scopeId);
  setParam(qs, "cursor", params.cursor);
  return fetchPage(
    client,
    `/api/v0/incidents/escalation-policies?${qs.toString()}`,
    "escalation_policies",
    mapEscalationPolicy,
    limit,
    options,
  );
}

export function loadOnCallSchedules(
  client: EshuApiClient,
  params: OnCallSchedulesParams = {},
  options?: EshuApiRequestOptions,
): Promise<IncidentCursorPage<FleetOnCallScheduleRow>> {
  const limit = clampLimit(params.limit);
  const qs = new URLSearchParams({ limit: String(limit) });
  setMinQueryParam(qs, params.q);
  setParam(qs, "schedule_id", params.scheduleId);
  setParam(qs, "escalation_policy_id", params.escalationPolicyId);
  setParam(qs, "service_id", params.serviceId);
  setParam(qs, "team_id", params.teamId);
  setParam(qs, "scope_id", params.scopeId);
  setParam(qs, "cursor", params.cursor);
  return fetchPage(
    client,
    `/api/v0/incidents/oncall?${qs.toString()}`,
    "schedules",
    mapOnCallSchedule,
    limit,
    options,
  );
}
