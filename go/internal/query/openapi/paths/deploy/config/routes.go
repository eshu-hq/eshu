// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

// Routes is the OpenAPI path fragment for POST /api/v0/deployment-config/query (#12308).
const Routes = `
    "/api/v0/deployment-config/query": {
      "post": {
        "tags": ["content"],
        "summary": "Query deployment configuration structural inventory",
        "description": "Returns bounded, metadata-only structural entities (datasources, JNDI resources, servlet/framework declarations, and secret references) extracted from deployment XML descriptors, Java .properties files, and Jinja2 XML/.properties server templates. Source caches and literal credential values are unconditionally withheld. Scoped tokens receive only entities belonging to their granted repositories.",
        "operationId": "listDeploymentConfigInventory",
        "x-scoped-token-support": true,
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "additionalProperties": false,
                "properties": {
                  "repo_id": {"type": "string", "maxLength": 512, "description": "Repository id or selector (resolved within caller grants)."},
                  "service_id": {"type": "string", "maxLength": 512, "description": "Workload or service node id resolved via Neo4j to owning repositories."},
                  "service_name": {"type": "string", "maxLength": 512, "description": "Workload or service name resolved via Neo4j to owning repositories."},
                  "config_kind": {"type": "string", "enum": ["datasource", "jndi_resource", "servlet_declaration", "secret_reference"], "description": "Optional deployment config entity kind."},
                  "provider": {"type": "string", "maxLength": 128, "description": "Optional secret reference provider filter (tolerant of future providers)."},
                  "jndi_name": {"type": "string", "maxLength": 512, "description": "Optional exact JNDI name filter."},
                  "host": {"type": "string", "maxLength": 512, "description": "Optional exact datasource or resource host filter."},
                  "limit": {"type": "integer", "minimum": 1, "maximum": 200, "default": 50, "description": "Maximum entities to return."},
                  "cursor": {"type": "string", "description": "Opaque next_cursor from a preceding page."}
                }
              }
            }
          }
        },
        "responses": {
          "200": {
            "description": "Bounded page of deployment configuration metadata entities",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "required": ["items", "count", "limit", "truncated", "pagination", "filters"],
                  "properties": {
                    "items": {
                      "type": "array",
                      "description": "Deployment configuration entities emitted by query/deploy/config from storage/postgres/deploy/config items.",
                      "items": {
                        "type": "object",
                        "description": "One metadata-only deployment config entity emitted by pgdeployconfig.Item.",
                        "required": ["entity_id", "repo_id", "relative_path", "entity_type", "entity_name", "start_line", "end_line", "language", "source_cache", "config_kind", "metadata"],
                        "properties": {
                          "entity_id": {"type": "string", "description": "Canonical entity id emitted by pgdeployconfig.Item.EntityID."},
                          "repo_id": {"type": "string", "description": "Owning repository id emitted by pgdeployconfig.Item.RepoID."},
                          "relative_path": {"type": "string", "description": "Repository-relative file path emitted by pgdeployconfig.Item.RelativePath."},
                          "entity_type": {"type": "string", "description": "Content entity type (Variable) emitted by pgdeployconfig.Item.EntityType."},
                          "entity_name": {"type": "string", "description": "Deterministic entity name emitted by pgdeployconfig.Item.EntityName."},
                          "start_line": {"type": "integer", "description": "1-based start line emitted by pgdeployconfig.Item.StartLine."},
                          "end_line": {"type": "integer", "description": "1-based end line emitted by pgdeployconfig.Item.EndLine."},
                          "language": {"type": "string", "description": "Parser language (deploy_config) emitted by pgdeployconfig.Item.Language."},
                          "source_cache": {"type": "string", "description": "Always empty string emitted by pgdeployconfig.Item.SourceCache."},
                          "config_kind": {"type": "string", "description": "Deployment config entity kind emitted by pgdeployconfig.Item.ConfigKind."},
                          "metadata": {
                            "type": "object",
                            "additionalProperties": true,
                            "description": "Structured non-secret metadata map emitted by pgdeployconfig.Item.Metadata."
                          }
                        }
                      }
                    },
                    "count": {"type": "integer", "description": "Entity count returned on this page emitted by deployconfig.Handler.writePage."},
                    "limit": {"type": "integer", "description": "Normalized page limit emitted by deployconfig.Handler.writePage."},
                    "truncated": {"type": "boolean", "description": "True when more matching rows exist emitted by deployconfig.Handler.writePage."},
                    "next_cursor": {"type": "string", "description": "Opaque cursor emitted by deployconfig.Handler.writePage when truncated is true."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata emitted by deployconfig.Handler.writePage."},
                    "filters": {
                      "type": "object",
                      "additionalProperties": false,
                      "description": "Echo of normalized request filters emitted by deployconfig.validatedRequest.filtersEcho.",
                      "properties": {
                        "repo_id": {"type": "string", "description": "Normalized repo_id filter echoed by filtersEcho."},
                        "service_id": {"type": "string", "description": "Normalized service_id filter echoed by filtersEcho."},
                        "service_name": {"type": "string", "description": "Normalized service_name filter echoed by filtersEcho."},
                        "config_kind": {"type": "string", "description": "Normalized config_kind filter echoed by filtersEcho."},
                        "provider": {"type": "string", "description": "Normalized provider filter echoed by filtersEcho."},
                        "jndi_name": {"type": "string", "description": "Normalized jndi_name filter echoed by filtersEcho."},
                        "host": {"type": "string", "description": "Normalized host filter echoed by filtersEcho."}
                      }
                    }
                  }
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "404": {"$ref": "#/components/responses/NotFound"},
          "409": {"$ref": "#/components/responses/Conflict"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "501": {"$ref": "#/components/responses/NotImplemented"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "504": {"$ref": "#/components/responses/GatewayTimeout"}
        }
      }
    },`
