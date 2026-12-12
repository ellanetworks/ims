# MCPTT Sign-in

Sign-in of MCPTT users through an identity provider.

## Get the Sign-in Settings

This path returns the sign-in settings.

| Method | Path                    |
| ------ | ----------------------- |
| GET    | `/api/v1/mcptt/sign-in` |

### Response Fields

| Field            | Type    | Description                                  |
| ---------------- | ------- | -------------------------------------------- |
| `enabled`        | boolean | Whether sign-in is on.                       |
| `issuer`         | string  | Issuer of the identity provider.             |
| `client_ids`     | array   | Client IDs of the MCPTT app.                 |
| `audience`       | string  | Audience of the access tokens.               |
| `ca_certificate` | string  | PEM CA certificate of the identity provider. |

### Sample Response

```
{
    "result": {
        "enabled": true,
        "issuer": "https://idp.example.com/realms/mcx",
        "client_ids": ["ella-mcptt"],
        "audience": "ella-ims",
        "ca_certificate": ""
    }
}
```

## Update the Sign-in Settings

This path replaces the sign-in settings.

| Method | Path                    |
| ------ | ----------------------- |
| PUT    | `/api/v1/mcptt/sign-in` |

### Request Body

| Field            | Type    | Required | Description                                                                 |
| ---------------- | ------- | -------- | --------------------------------------------------------------------------- |
| `enabled`        | boolean | Yes      | Whether sign-in is on.                                                      |
| `issuer`         | string  | Yes      | Issuer of the identity provider.                                            |
| `client_ids`     | array   | Yes      | Client IDs of the MCPTT app.                                                |
| `audience`       | string  | Yes      | Audience of the access tokens.                                              |
| `ca_certificate` | string  | Yes      | PEM CA certificate of the identity provider. Empty to use the system roots. |

### Sample Request

```
{
    "enabled": true,
    "issuer": "https://idp.example.com/realms/mcx",
    "client_ids": ["ella-mcptt"],
    "audience": "ella-ims",
    "ca_certificate": ""
}
```
