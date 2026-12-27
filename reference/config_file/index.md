# Configuration File

Ella IMS is configured using a YAML file. Start Ella IMS with the `--config` flag to specify its path. Unknown keys are rejected.

## Parameters

- `logging` (object, optional): The logging configuration.
  - `level` (string, optional): The log level: `debug`, `info`, `warn`, or `error`. Default `info`.
- `db` (object): The database configuration.
  - `path` (string): The path to the SQLite database file. Its directory also holds `node.db`, the node's own database, and `raft/`, the node's Raft log and identity.
- `api` (object): The HTTP API and UI.
  - `address` (string): The IP address to listen on. `0.0.0.0` or `::` for all IPv4 and IPv6 addresses.
  - `port` (int, optional): The TCP port to listen on. Default `5020`.
  - `tls` (object, optional): Serve over HTTPS. Default: plain HTTP.
    - `cert` (string): The path to the PEM certificate chain, the server's certificate first.
    - `key` (string): The path to the PEM private key.
- `sip` (object): SIP, for every CSCF.
  - `name` (string): The network interface whose addresses the CSCFs listen on and phones reach. Either `name` or `addresses` must be set.
  - `addresses` (list of strings): The IP addresses the CSCFs listen on and phones reach. Specific addresses, not `0.0.0.0` or `::`. Either `name` or `addresses` must be set.
  - Ports `5110` and `22000`–`22999` of these addresses are reserved for the echo number: no other port of this file may use them on these addresses.
  - `trusted_networks` (list of strings, optional): The networks, in CIDR notation, of the other nodes of the trust domain, such as Application Servers. The S-CSCF accepts requests only from them, the I-CSCF accepts their asserted identities, and Application Servers are sent requests only in them. Must not cover every address of a family. See [Security](https://docs.ellanetworks.com/ims/explanation/security/#the-trust-domain).
- `pcscf` (object, optional): The P-CSCF.
  - `port` (int, optional): The SIP port, UDP and TCP. Default `5060`.
  - `ipsec` (object, optional): The IPsec ports.
    - `server_port` (int, optional): The protected server port. Default `5063`.
    - `client_ports` (list of 2 ints, optional): The protected client ports. Default `[5064, 5065]`.
- `icscf` (object, optional): The I-CSCF.
  - `port` (int, optional): The SIP port, UDP and TCP. Default `5070`.
- `ecscf` (object, optional): The E-CSCF, which routes emergency calls to the IBCF. Runs only with `ibcf`.
  - `port` (int, optional): The SIP port, used only inside the node; nothing listens on it on the network. Default `5075`.
- `scscf` (object, optional): The S-CSCF.
  - `port` (int, optional): The SIP port, UDP and TCP. Default `5080`.
  - `as_timeout` (duration, optional): How long an Application Server has to respond before the default handling of its iFC applies, e.g. `4s`. Under `32s`. Default `4s`.
- `diameter` (object): Diameter, to the HSS and the PCRF.
  - `name` (string): The network interface of the Diameter connections, on all its addresses, advertised to peers. Either `name` or `address` must be set.
  - `address` (string): The IP address of the Diameter connections, advertised to peers. A specific address, not `0.0.0.0` or `::`. Either `name` or `address` must be set.
  - `port` (int, optional): The port. Default `3868`.
  - `host_label` (string, optional): The first label of the node's [Diameter host](https://docs.ellanetworks.com/ims/reference/connectivity/#diameter-identity). Default `ims-` and the last 12 hex characters of the node ID.
- `n5` (object, optional): N5, to a PCF. Required to select the PCF as the policy function.
  - `notify` (object): Where the P-CSCF receives the PCF's notifications.
    - `address` (string): The IP address. A specific address, not `0.0.0.0` or `::`.
    - `port` (int, optional): The TCP port. `0`, the default, lets the system choose one. Must differ from the other TCP ports on its address.
  - `tls` (object, optional): Mutual TLS on N5. Required for a PCF URI with the `https` scheme. The files are read when the PCF URI is set.
    - `ca` (string): The path to the PEM file of the CA certificates that the PCF's certificate must chain to.
    - `cert` (string): The path to the PEM file of Ella IMS's certificate, presented as both client and server. Must be valid for `n5.notify.address`.
    - `key` (string): The path to the PEM file of the certificate's private key.
- `mcptt` (object, optional): The built-in MCPTT server. When absent, the MCPTT server doesn't run and opens no ports.
  - `mode` (string, optional): `ims`, the default, or `direct`: the MCPTT server is the registrar of its clients, without the IMS, for labs and tests.
  - `port` (int, optional): The SIP port on each of `sip.addresses`. In `direct` mode, the UDP and TCP port clients send to. Default `5090`.
  - `media` (object): The media relay.
    - `address` (string): The IP address of the media sockets.
    - `advertise` (string, optional): The IP address in the SDP, of the same family as `address`. Required if `address` is `0.0.0.0` or `::`. Default `address`.
    - `min_port` (int, optional): The first port of the voice legs. Even. Default `20000`.
    - `max_port` (int, optional): The last port of the voice legs. Default `20999`.
    - `control_port` (int, optional): The port of the floor control channels, outside the voice legs' range. Default `21000`.
    - On an address of `sip.addresses`, the ports stay outside `22000`–`22999` and differ from `5110`.
- `ibcf` (object, optional): The IBCF, the border towards [SIP trunks](https://docs.ellanetworks.com/ims/explanation/sip_trunks/index.md). When absent, the IBCF doesn't run and opens no ports.
  - `port` (int, optional): The SIP port of the IBCF on each of `sip.addresses`, towards the I-CSCF and the S-CSCF. Default `5085`.
  - `external` (object): Where carriers reach Ella IMS, on SIP port `5060`, UDP and TCP, and TLS port `5061`.
    - `addresses` (list of objects): One IPv4 address, one IPv6 address, or one of each.
      - `address` (string): The IP address. A specific address, not `0.0.0.0` or `::`, neither in `sip.addresses` nor in `sip.trusted_networks`.
      - `advertise` (string, optional): The public address, of the same family, when Ella IMS is behind a 1:1 NAT that keeps ports. Default `address`.
    - `tls` (object, optional): Ella IMS's certificate, to accept TLS connections from carriers.
      - `cert` (string): The path to the PEM certificate chain, the leaf first.
      - `key` (string): The path to the PEM private key.
  - `media` (object, optional): The UDP ports of the voice of calls over SIP trunks, on `sip.addresses` and on `ibcf.external.addresses`. Two ports per call on each.
    - `min_port` (int, optional): The first port. Even, from `1024`. Default `10000`.
    - `max_port` (int, optional): The last port. Default `19999`. The range stays outside `22000`–`22999` and does not include `5110`.
- `cluster` (object, optional): The cluster port. Required to create or join a [cluster](https://docs.ellanetworks.com/ims/explanation/high_availability/index.md).
  - `address` (string): The IP address to listen on. `0.0.0.0` or `::` for all addresses, with `advertise` set.
  - `port` (int, optional): The TCP port to listen on. Default `7000`.
  - `advertise` (string, optional): The `host:port` the other nodes reach this node at. A specific address or a host name. Default `address:port`.
  - `join` (list of strings, optional): The `host` or `host:port` of the other nodes, on `port` when the port is left out. Each name resolves to all its addresses.
  - `bootstrap_expect` (int, optional): The number of nodes that form a new cluster together. 2 or more. Requires `join`.
  - `secret_file` (string): The path to the cluster secret: base64 keys of at least 32 bytes, one per line, the first used to sign. Required with `join`.
- `encryption` (object, optional): [Encryption at rest](https://docs.ellanetworks.com/ims/explanation/encryption_at_rest/index.md).
  - `key` (object, optional): The encryption key. Default: a key file next to the database.
    - `type` (string, optional): `file` or `pkcs11`. Default `file`.
    - `file` (object, optional): With `type: file`.
      - `path` (string, optional): The path to the key file: one line of base64, of at least 32 bytes. Created when absent. Default `encryption.key` in the database's directory.
    - `pkcs11` (object): With `type: pkcs11`. The key is on an HSM. Not available on the snap. See [Use an HSM](https://docs.ellanetworks.com/ims/how_to/use_an_hsm/index.md).
      - `library` (string): The absolute path to the HSM's PKCS#11 library.
      - `token_label` (string): The label of the token. Either `token_label` or `slot` must be set.
      - `slot` (int): The slot number. Either `token_label` or `slot` must be set.
      - `pin_file` (string): The path to a file holding the user PIN, on one line.
      - `key_label` (string): The label of the key.
      - `mechanism` (string): `aes-gcm`, for an AES-256 key with a check value, or `rsa-oaep`, for an RSA key of 3072 bits or more, with SHA-256. See the [validated HSMs](https://docs.ellanetworks.com/ims/reference/system_reqs/#hsms).
  - `previous_key` (object, optional): The key being replaced, while [changing the encryption key](https://docs.ellanetworks.com/ims/how_to/change_the_encryption_key/index.md), or the key of a backup to restore. Same fields as `key`. Must differ from `key`.
- `telemetry` (object, optional): The [traces](https://docs.ellanetworks.com/ims/reference/observability/#traces).
  - `enabled` (boolean, optional): Export traces. Default `false`.
  - `otlp_endpoint` (string): The `host:port` of an OTLP/gRPC collector, over plain gRPC. Required when `enabled` is `true`.

The key file, the `pin_file`, the `previous_key` file, the TLS keys and the cluster secret must be mode `0600` or stricter when owned by the user running Ella IMS, `0640` or stricter when owned by root. Ella IMS refuses to start otherwise.

## Example

```
logging:
  level: info
db:
  path: ims.db
api:
  address: 0.0.0.0
  port: 5020
sip:
  addresses: [10.6.0.5]
pcscf:
  port: 5060
  ipsec:
    server_port: 5063
    client_ports: [5064, 5065]
icscf:
  port: 5070
scscf:
  port: 5080
ibcf:
  port: 5085
  external:
    addresses:
      - address: 10.0.0.5
        advertise: 203.0.113.5
    tls:
      cert: /etc/ims/tls/ibcf.crt
      key: /etc/ims/tls/ibcf.key
  media:
    min_port: 10000
    max_port: 19999
diameter:
  address: 10.3.0.5
  port: 3868
cluster:
  address: 10.0.0.1
  port: 7000
telemetry:
  enabled: true
  otlp_endpoint: localhost:4317
```
