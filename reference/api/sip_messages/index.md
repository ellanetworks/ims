# SIP Messages

SIP messages are the messages that Ella IMS exchanged with phones, SIP trunks, application servers and other networks, as captured on each node.

## List SIP Messages

This path returns the list of SIP messages.

| Method | Path                   |
| ------ | ---------------------- |
| GET    | `/api/v1/sip-messages` |

### Query Parameters

| Name        | In    | Type | Default | Allowed                           | Description                                                                                            |
| ----------- | ----- | ---- | ------- | --------------------------------- | ------------------------------------------------------------------------------------------------------ |
| `start`     | query | str  |         |                                   | Inclusive lower bound of the capture time, RFC 3339. Unbounded when omitted.                           |
| `end`       | query | str  |         |                                   | Exclusive upper bound of the capture time, RFC 3339. Unbounded when omitted.                           |
| `call_id`   | query | str  |         |                                   | Exact Call-ID.                                                                                         |
| `search`    | query | str  |         |                                   | Substring of the Call-ID, the private identity, the From, To or Request-URI, or the asserted identity. |
| `method`    | query | str  |         |                                   | Method of the request, or of the request a response answers. Case is ignored.                          |
| `status`    | query | str  |         | `100`…`699`, `1xx`…`6xx`          | Status code or class. Selects responses only.                                                          |
| `role`      | query | str  |         | `pcscf`, `icscf`, `scscf`, `ibcf` | Function of the IMS that sent or received the message.                                                 |
| `direction` | query | str  |         | `received`, `sent`                | Direction, seen from the IMS.                                                                          |
| `page`      | query | int  | `1`     | `>= 1`                            | 1-based page index.                                                                                    |
| `per_page`  | query | int  | `25`    | `1…100`                           | Number of items per page.                                                                              |

### Response Fields

| Field         | Type   | Description                                                                 |
| ------------- | ------ | --------------------------------------------------------------------------- |
| `id`          | int    | Message identifier, unique on the node.                                     |
| `timestamp`   | string | Capture time, RFC 3339.                                                     |
| `direction`   | string | `received` or `sent`.                                                       |
| `role`        | string | `pcscf`, `icscf`, `scscf` or `ibcf`.                                        |
| `transport`   | string | `udp`, `tcp` or `tls`.                                                      |
| `local`       | string | Address and port of the IMS.                                                |
| `remote`      | string | Address and port of the peer.                                               |
| `trunk_id`    | string | ID of the SIP trunk. Absent for a message not exchanged with a SIP trunk.   |
| `trunk_name`  | string | Name of that SIP trunk now.                                                 |
| `method`      | string | Method of the request, or of the request the response answers.              |
| `status`      | int    | Status code. Absent for a request.                                          |
| `reason`      | string | Reason phrase of the response, as sent. Absent for a request.               |
| `call_id`     | string | Call-ID.                                                                    |
| `icid`        | string | icid-value of the P-Charging-Vector.                                        |
| `from`        | string | URI of the From header.                                                     |
| `to`          | string | URI of the To header.                                                       |
| `request_uri` | string | Request-URI. Absent for a response.                                         |
| `asserted`    | string | First P-Asserted-Identity.                                                  |
| `impi`        | string | Private user identity from the Authorization or Proxy-Authorization header. |

A value absent from the message is absent from the response.

### Sample Response

```
{
    "result": {
        "items": [
            {
                "id": 1873,
                "timestamp": "2026-12-07T12:00:01.456Z",
                "direction": "sent",
                "role": "ibcf",
                "transport": "udp",
                "local": "203.0.113.10:5060",
                "remote": "198.51.100.20:5060",
                "trunk_id": "019a5a3e-1b2c-7d4e-8f60-1a2b3c4d5e6f",
                "trunk_name": "Carrier",
                "method": "INVITE",
                "status": 486,
                "reason": "Busy Here",
                "call_id": "b95c5d87f77821@203.0.113.10",
                "icid": "2b3c4d5e6f7a8b9c",
                "from": "sip:+15550000002@carrier.example.com",
                "to": "sip:+15550000001@ims.mnc001.mcc001.3gppnetwork.org"
            },
            {
                "id": 1872,
                "timestamp": "2026-12-07T12:00:00.123Z",
                "direction": "received",
                "role": "pcscf",
                "transport": "udp",
                "local": "10.0.0.5:5060",
                "remote": "10.45.0.3:5060",
                "method": "INVITE",
                "call_id": "a84b4c76e66710@10.45.0.3",
                "icid": "1a2b3c4d5e6f7a8b",
                "from": "sip:+15550000001@ims.mnc001.mcc001.3gppnetwork.org",
                "to": "tel:+15550000002",
                "request_uri": "tel:+15550000002"
            }
        ],
        "page": 1,
        "per_page": 25,
        "total_count": 2
    }
}
```

## Get a SIP Message

This path returns a specific SIP message.

| Method | Path                        |
| ------ | --------------------------- |
| GET    | `/api/v1/sip-messages/{id}` |

### Path Parameters

| Name | Type | Description         |
| ---- | ---- | ------------------- |
| `id` | int  | Message identifier. |

### Response Fields

The fields of [List SIP Messages](#list-sip-messages), and:

| Field | Type   | Description                            |
| ----- | ------ | -------------------------------------- |
| `raw` | string | The message as it crossed the network. |

### Sample Response

```
{
    "result": {
        "id": 1873,
        "timestamp": "2026-12-07T12:00:01.456Z",
        "direction": "sent",
        "role": "ibcf",
        "transport": "udp",
        "local": "203.0.113.10:5060",
        "remote": "198.51.100.20:5060",
        "trunk_id": "019a5a3e-1b2c-7d4e-8f60-1a2b3c4d5e6f",
        "trunk_name": "Carrier",
        "method": "INVITE",
        "status": 486,
        "reason": "Busy Here",
        "call_id": "b95c5d87f77821@203.0.113.10",
        "icid": "2b3c4d5e6f7a8b9c",
        "from": "sip:+15550000002@carrier.example.com",
        "to": "sip:+15550000001@ims.mnc001.mcc001.3gppnetwork.org",
        "raw": "SIP/2.0 486 Busy Here\r\nVia: SIP/2.0/UDP 198.51.100.20:5060;branch=z9hG4bK776asdhds\r\n..."
    }
}
```

## Clear SIP Messages

This path deletes all SIP messages.

| Method | Path                   |
| ------ | ---------------------- |
| DELETE | `/api/v1/sip-messages` |

### Response Fields

| Field     | Type | Description                 |
| --------- | ---- | --------------------------- |
| `deleted` | int  | Number of messages deleted. |

### Sample Response

```
{
    "result": {
        "deleted": 1873
    }
}
```

## Get SIP Message Settings

This path returns the SIP message settings.

| Method | Path                            |
| ------ | ------------------------------- |
| GET    | `/api/v1/sip-messages/settings` |

### Response Fields

| Field            | Type    | Description                       |
| ---------------- | ------- | --------------------------------- |
| `enabled`        | boolean | Whether messages are captured.    |
| `retention_days` | int     | Number of days messages are kept. |

### Sample Response

```
{
    "result": {
        "enabled": true,
        "retention_days": 1
    }
}
```

## Update SIP Message Settings

This path updates the SIP message settings.

| Method | Path                            |
| ------ | ------------------------------- |
| PUT    | `/api/v1/sip-messages/settings` |

### Request Body

| Field            | Type    | Required | Description                    |
| ---------------- | ------- | -------- | ------------------------------ |
| `enabled`        | boolean | Yes      | Whether messages are captured. |
| `retention_days` | int     | Yes      | 1–365.                         |

### Sample Request

```
{
    "enabled": true,
    "retention_days": 2
}
```

### Sample Response

The settings, as in [Get SIP Message Settings](#get-sip-message-settings).
