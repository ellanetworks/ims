# Ella IMS

**Ella IMS** lets subscribers of a private 4G or 5G network make voice and video calls. It is an IP Multimedia Subsystem (IMS) that runs as a single application, designed to be easy to operate, reliable, and secure.

## Key features

- **Voice and Video over 4G and 5G**: Ella IMS follows 3GPP standards for VoLTE and VoNR calls. It has been validated with Ella Core, Open5GS and commercial phones.
- **SIP Trunks**: Connect your private network to the public phone network.
- **Emergency Calls**: Route emergency calls to a Public Safety Answering Point (PSAP) over an emergency SIP trunk, with the location of the caller's cell.
- **SMS over IP**: A built-in IP-SM-GW lets phones send and receive SMS over IMS through your SMSC, such as Ella SMSC.
- **SIM-Based Security**: Phones authenticate with their SIM against your existing HSS (IMS-AKA over Cx), and their signalling is protected by IPsec.
- **Voice QoS**: Request QoS for calls from the 4G or 5G core: PCRF over Rx, or PCF over N5 with optional mutual TLS.
- **Application Servers**: Connect voicemail, conferencing, supplementary services and other value-added services, routed per subscriber by your HSS (iFCs over ISC).
- **Push-to-Talk**: A built-in MCPTT server for group calls with floor control, and an Android client.
- **Call Visibility**: Call records show who called whom, when, for how long and how the call ended. SIP messages at the IMS boundary are captured for troubleshooting.
- **Scalable**: Serve up to 50,000 registered subscribers on a single node.
- **Highly Available**: Deploy Ella IMS as a high-availability cluster to ensure continuous operation with failover capabilities.
- **Single Sign-On**: Users log in through an identity provider, such as Google, Microsoft or Okta, over OpenID Connect.
- **Encrypted Secrets**: Secrets are encrypted at rest, in the database and in backups, with the key in a file or on an HSM.
- **Easy to Operate**: A single binary with an embedded database, a web UI and a RESTful API. Monitor your IMS with logs, metrics (Prometheus), traces (OTel) and profiles, keep track of who did what with audit logs, and back up and restore your data. Install with snap, Docker or Kubernetes.

## In this documentation

- [**Tutorials**](https://docs.ellanetworks.com/ims/tutorials/index.md)

  ______________________________________________________________________

  **Start here**: a hands-on introduction to Ella IMS. Make your first voice call.

- [**How-to Guides**](https://docs.ellanetworks.com/ims/how_to/index.md)

  ______________________________________________________________________

  **Step-by-step guides** covering key operations and common tasks.

- [**Reference**](https://docs.ellanetworks.com/ims/reference/index.md)

  ______________________________________________________________________

  **Technical information** - API, configuration, metrics, and more.

- [**Explanation**](https://docs.ellanetworks.com/ims/explanation/index.md)

  ______________________________________________________________________

  **Discussion and clarification** of key topics.
