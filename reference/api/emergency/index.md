# Emergency

## Get the Emergency Settings

This path returns the emergency call settings.

| Method | Path                |
| ------ | ------------------- |
| GET    | `/api/v1/emergency` |

### Response Fields

| Field                   | Type    | Description                                                                                                                                 |
| ----------------------- | ------- | ------------------------------------------------------------------------------------------------------------------------------------------- |
| `enabled`               | boolean | Whether emergency calls are served. When `false`, emergency requests get a 380 (Alternative Service) and emergency registrations get a 403. |
| `reason`                | string  | Reason in the 380 (Alternative Service) answers to emergency requests.                                                                      |
| `service_urns`          | array   | Emergency service URNs recognised. Always includes `urn:service:sos`.                                                                       |
| `numbers`               | array   | Emergency numbers recognised, in order.                                                                                                     |
| `numbers[].number`      | string  | Number, digits only.                                                                                                                        |
| `numbers[].service_urn` | string  | Service URN the number maps to.                                                                                                             |
| `numbers[].action`      | string  | `accept` or `alternative_service`.                                                                                                          |
| `provider`              | object  | The operator, as sent to the PSAP. Absent when not set.                                                                                     |
| `provider.name`         | string  | Operator name.                                                                                                                              |
| `provider.id`           | string  | Operator identifier.                                                                                                                        |
| `provider.id_series`    | string  | Issuer of `id`: `NENA`, `domain`, or empty.                                                                                                 |
| `provider.contact`      | string  | `tel` or `sip` URI of the operator's 24/7 support for PSAPs.                                                                                |
| `provider.languages`    | array   | Language tags spoken at `contact`, preferred first.                                                                                         |

### Sample Response

```
{
    "result": {
        "enabled": false,
        "reason": "Emergency calls are not supported on this network",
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

| Field                   | Type    | Required | Description                                                                                                                     |
| ----------------------- | ------- | -------- | ------------------------------------------------------------------------------------------------------------------------------- |
| `enabled`               | boolean | Yes      |                                                                                                                                 |
| `reason`                | string  | Yes      | 1 to 200 characters.                                                                                                            |
| `service_urns`          | array   | Yes      | Up to 64 unique lowercase URNs, `urn:service:sos` or its sub-services. Must include `urn:service:sos`.                          |
| `numbers`               | array   | Yes      | Up to 64 numbers, each unique.                                                                                                  |
| `numbers[].number`      | string  | Yes      | 2 to 15 digits.                                                                                                                 |
| `numbers[].service_urn` | string  | Yes      | One of `service_urns`.                                                                                                          |
| `numbers[].action`      | string  | Yes      | `accept` or `alternative_service`.                                                                                              |
| `provider`              | object  | No       | Required to enable.                                                                                                             |
| `provider.name`         | string  | Yes      | 1 to 200 characters.                                                                                                            |
| `provider.id`           | string  | No       | With `id_series` `NENA`, `urn:nena:companyid:` and the NENA Company ID. With `domain`, a domain name. Default: the home domain. |
| `provider.id_series`    | string  | No       | `NENA` or `domain`. Required with `id`.                                                                                         |
| `provider.contact`      | string  | Yes      | A `tel` or `sip` URI.                                                                                                           |
| `provider.languages`    | array   | Yes      | 1 to 8 language tags.                                                                                                           |

Enabling requires `provider` and a default route with at least one enabled trunk. Otherwise the response is 409.

The response is the same as for [Get the Emergency Settings](#get-the-emergency-settings).

### Sample Request

```
{
    "enabled": true,
    "reason": "Emergency calls are not supported on this network",
    "service_urns": ["urn:service:sos", "urn:service:sos.police"],
    "numbers": [
        {"number": "999", "service_urn": "urn:service:sos", "action": "accept"},
        {"number": "101", "service_urn": "urn:service:sos.police", "action": "alternative_service"}
    ]
}
```

## List the Emergency Routes

This path returns the emergency routes, which choose the PSAP trunks of a call.

| Method | Path                       |
| ------ | -------------------------- |
| GET    | `/api/v1/emergency-routes` |

### Response Fields

| Field            | Type   | Description                                                                                      |
| ---------------- | ------ | ------------------------------------------------------------------------------------------------ |
| `items[].id`     | string | Route identifier.                                                                                |
| `items[].name`   | string | Route name.                                                                                      |
| `items[].cell`   | object | Cell the route covers: `rat` (`eutra` or `nr`), `mcc`, `mnc`, `cell_identity`. `null` otherwise. |
| `items[].trunks` | array  | Emergency SIP trunk identifiers, in the order calls try them.                                    |

A route without `cell` is the default route. A call takes the route of its cell, else the default route.

### Sample Response

```
{
    "result": {
        "items": [
            {
                "id": "0192a000-0000-7000-8000-000000000093",
                "name": "County PSAP",
                "cell": {"rat": "eutra", "mcc": "310", "mnc": "410", "cell_identity": "019C501"},
                "trunks": ["0192a000-0000-7000-8000-000000000091"]
            }
        ]
    }
}
```

## Get an Emergency Route

This path returns an emergency route.

| Method | Path                            |
| ------ | ------------------------------- |
| GET    | `/api/v1/emergency-routes/{id}` |

The response is one item of [List the Emergency Routes](#list-the-emergency-routes).

## Create or Update an Emergency Route

This path creates an emergency route, or replaces one.

| Method | Path                            |
| ------ | ------------------------------- |
| POST   | `/api/v1/emergency-routes`      |
| PUT    | `/api/v1/emergency-routes/{id}` |

### Request Body

| Field    | Type   | Required | Description                                                                             |
| -------- | ------ | -------- | --------------------------------------------------------------------------------------- |
| `name`   | string | Yes      | 1 to 64 characters, unique ignoring case.                                               |
| `cell`   | object | No       | `rat`, `mcc`, `mnc`, and `cell_identity`: 7 hexadecimal digits for `eutra`, 9 for `nr`. |
| `trunks` | array  | Yes      | Emergency SIP trunk identifiers, each once.                                             |

No two routes may cover the same cell, and there is at most one default route (409). The response is the route as stored.

## Delete an Emergency Route

This path deletes an emergency route.

| Method | Path                            |
| ------ | ------------------------------- |
| DELETE | `/api/v1/emergency-routes/{id}` |

Deleting the last usable default route while emergency calls are enabled gets 409.

## List the Cell Locations

This path returns the cell locations, which emergency calls carry to the PSAP.

| Method | Path                     |
| ------ | ------------------------ |
| GET    | `/api/v1/cell-locations` |

### Query Parameters

| Parameter  | Description             |
| ---------- | ----------------------- |
| `page`     | Default `1`.            |
| `per_page` | 1 to 100. Default `25`. |

### Response Fields

| Field                             | Type    | Description                                                                                                 |
| --------------------------------- | ------- | ----------------------------------------------------------------------------------------------------------- |
| `items[].id`                      | string  | Location identifier.                                                                                        |
| `items[].cell`                    | object  | Cell located, as in emergency routes.                                                                       |
| `items[].latitude`                | number  | WGS 84 latitude of the centre of the area served, in degrees.                                               |
| `items[].longitude`               | number  | WGS 84 longitude, in degrees.                                                                               |
| `items[].radius_m`                | number  | Radius of the area served at 90 % confidence, in metres.                                                    |
| `items[].civic_address`           | object  | RFC 5139 elements `country`, `A1`, `A3`, `RD`, `HNO`, `PC`, `BLD`, `FLR`, `UNIT`, `ROOM`. `null` when none. |
| `items[].civic_validated_at`      | string  | When the civic address was validated. `null` when not validated.                                            |
| `items[].updated_at`              | string  | Last change.                                                                                                |
| `page`, `per_page`, `total_count` | integer | Pagination.                                                                                                 |

## Get a Cell Location

This path returns a cell location.

| Method | Path                          |
| ------ | ----------------------------- |
| GET    | `/api/v1/cell-locations/{id}` |

## Create or Update a Cell Location

This path creates the location of a cell, or replaces it.

| Method | Path                          |
| ------ | ----------------------------- |
| POST   | `/api/v1/cell-locations`      |
| PUT    | `/api/v1/cell-locations/{id}` |

### Request Body

| Field                | Type   | Required | Description                                                                                 |
| -------------------- | ------ | -------- | ------------------------------------------------------------------------------------------- |
| `cell`               | object | Yes      | As in emergency routes.                                                                     |
| `latitude`           | number | Yes      | -90 to 90.                                                                                  |
| `longitude`          | number | Yes      | -180 to 180.                                                                                |
| `radius_m`           | number | Yes      | More than 0, at most 100000.                                                                |
| `civic_address`      | object | No       | `country` is required: two capital letters (ISO 3166). Other elements up to 256 characters. |
| `civic_validated_at` | string | No       | RFC 3339 time. Requires `civic_address`.                                                    |

A cell has at most one location (409). At most 50000 locations.

## Delete a Cell Location

This path deletes a cell location.

| Method | Path                          |
| ------ | ----------------------------- |
| DELETE | `/api/v1/cell-locations/{id}` |
