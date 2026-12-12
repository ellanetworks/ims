# Ella IMS (beta)

<p align="center">
  <img src="docs/images/logo.svg" alt="Ella IMS" width="120"/>
</p>

[![ella-ims](https://snapcraft.io/ella-ims/badge.svg)](https://snapcraft.io/ella-ims)
<a href="https://catalog.redhat.com/en/software/container-stacks/detail/6b09c11520dcf6e2298b9059"><img src="docs/images/certified-for-red-hat-openshift.svg" alt="Certified for Red Hat OpenShift" height="20"></a>

**Ella IMS** lets subscribers of a private 4G or 5G network make voice and video calls. It is an IP Multimedia Subsystem (IMS) that runs as a single application. It is designed to be easy to operate, reliable, and secure.

[Get Started Now!](https://docs.ellanetworks.com/ims/tutorials/first_voice_call/)

## Key Features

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

## Quick Links

- [Website](https://ellanetworks.com/)
- [Documentation](https://docs.ellanetworks.com/ims/)
- [Snap Store Listing](https://snapcraft.io/ella-ims)
- [Ella Core](https://github.com/ellanetworks/core)
- [Contributing](CONTRIBUTING.md)

## License

Ella IMS is licensed under Business Source (BUSL-1.1).

You need a [Production License](https://ellanetworks.com/pricing) to run Ella IMS in production. For more information, view our [License FAQ](https://ellanetworks.com/license-faq).
