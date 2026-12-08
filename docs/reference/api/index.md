---
description: RESTful API reference for managing Ella IMS.
---

# API

## Authentication

Requests send a token in the `Authorization` header:

```
Authorization: Bearer <token>
```

The token is either:

- an access token, from [log in](auth.md#log-in) or [refresh the access token](auth.md#refresh-the-access-token), valid for 15 minutes;
- an [API token](users.md#create-an-api-token), which starts with `ellaims_`.

These paths take no token: `GET /api/v1/livez`, `GET /api/v1/readyz`, `GET /api/v1/status`, `GET /api/v1/metrics`, `GET /api/v1/openapi.yaml`, `POST /api/v1/init`, `POST /api/v1/cluster/join`, `POST /api/v1/auth/login`, `/refresh` and `/logout`, and `GET /api/v1/auth/oidc`, `/oidc/login` and `/oidc/callback`.

### Roles

| Role            | `role_id` | Allows |
| --------------- | --------- | ------ |
| Admin           | `1`       | Everything. |
| Read Only       | `2`       | Reading the settings, the registrations, the call records, the MCPTT state and the [cluster](cluster.md). |
| Network Manager | `3`       | Read Only, plus changing the settings and re-authenticating registrations. |

Only an Admin manages users and the [cluster](cluster.md), [backs up and restores](backup.md), and reads and clears [SIP messages](sip_messages.md) and changes their capture settings. Every user reads its own user, changes its own password, and manages its own API tokens.

An API token has the role of its user, but cannot create API tokens, change a password, manage users, or update the [single sign-on](oidc.md#update-the-oidc-settings) settings.

## Responses

Ella IMS's API responses are JSON objects. A successful response carries a `result`:

```json
{
    "result": "Result content"
}
```

A failed response carries an `error`:

```json
{
    "error": "Error message"
}
```

`GET /api/v1/livez` answers 204 with no body. `GET /api/v1/metrics` returns text in the [Prometheus exposition format](https://prometheus.io/docs/instrumenting/exposition_formats/#text-format-details), `GET /api/v1/openapi.yaml` returns YAML, and unknown paths and methods answer in plain text.

## OpenAPI Specification

The full API is described by an [OpenAPI 3.1](https://spec.openapis.org/oas/v3.1.0) specification embedded in the binary. Fetch it from any running Ella IMS instance:

```
GET /api/v1/openapi.yaml
```

## Status codes

- 200 - Success.
- 201 - Created.
- 202 - Accepted.
- 204 - No content.
- 400 - Bad request.
- 401 - Missing, invalid or expired token.
- 403 - Not allowed for the role or the token.
- 404 - Not found.
- 405 - Method not allowed.
- 409 - Conflict.
- 410 - The node was removed from the cluster. See [Remove a Member](cluster.md#remove-a-member).
- 429 - Too many requests. `Retry-After` is the seconds to wait.
- 500 - Internal server error.
- 502 - The identity provider cannot be reached or used, see [Update the OIDC settings](oidc.md#update-the-oidc-settings), or no cluster member answered a join, see [Join a Cluster](cluster.md#join-a-cluster).
- 503 - Service unavailable, or not ready. See [Check readiness](status.md#check-readiness).
