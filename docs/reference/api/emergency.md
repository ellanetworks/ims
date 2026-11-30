---
description: RESTful API reference for the emergency call settings.
---

# Emergency

## Get the Emergency Settings

| Method | Path                |
| ------ | ------------------- |
| GET    | `/api/v1/emergency` |

### Response Fields

| Field                     | Type    | Description |
| ------------------------- | ------- | ----------- |
| `enabled`                 | boolean | Whether emergency calls are served. When `false`, emergency requests get a 380 (Alternative Service) and emergency registrations get a 403. |
| `reason`                  | string  | Reason in the 380 (Alternative Service) answers to emergency requests. |
| `registration_expires`    | int     | Longest emergency registration, in seconds. |
| `service_urns`            | array   | Emergency service URNs recognised. Always includes `urn:service:sos`. |
| `numbers`                 | array   | Emergency numbers recognised, in order. |
| `numbers[].number`        | string  | Number, digits only. |
| `numbers[].service_urn`   | string  | Service URN the number maps to. |
| `numbers[].action`        | string  | `accept` or `alternative_service`. |

### Sample Response

```json
{
    "result": {
        "enabled": false,
        "reason": "Emergency calls are not supported on this network",
        "registration_expires": 3600,
        "service_urns": ["urn:service:sos", "urn:service:sos.police"],
        "numbers": [
            {"number": "112", "service_urn": "urn:service:sos", "action": "accept"},
            {"number": "911", "service_urn": "urn:service:sos", "action": "accept"}
        ]
    }
}
```

## Update the Emergency Settings

This path replaces all the emergency settings.

| Method | Path                |
| ------ | ------------------- |
| PUT    | `/api/v1/emergency` |

### Request Body

| Field                   | Type    | Required | Description |
| ----------------------- | ------- | -------- | ----------- |
| `enabled`               | boolean | Yes      | |
| `reason`                | string  | Yes      | 1 to 200 characters. |
| `registration_expires`  | int     | Yes      | 300 to 86400. |
| `service_urns`          | array   | Yes      | Up to 64 unique lowercase URNs, `urn:service:sos` or its sub-services. Must include `urn:service:sos`. |
| `numbers`               | array   | Yes      | Up to 64 numbers, each unique. |
| `numbers[].number`      | string  | Yes      | 2 to 15 digits. |
| `numbers[].service_urn` | string  | Yes      | One of `service_urns`. |
| `numbers[].action`      | string  | Yes      | `accept` or `alternative_service`. |

The response is the same as for [Get the Emergency Settings](#get-the-emergency-settings).

### Sample Request

```json
{
    "enabled": true,
    "reason": "Emergency calls are not supported on this network",
    "registration_expires": 3600,
    "service_urns": ["urn:service:sos", "urn:service:sos.police"],
    "numbers": [
        {"number": "999", "service_urn": "urn:service:sos", "action": "accept"},
        {"number": "101", "service_urn": "urn:service:sos.police", "action": "alternative_service"}
    ]
}
```
