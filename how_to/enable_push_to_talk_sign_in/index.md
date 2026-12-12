# Enable Push-to-Talk Sign-in

This guide makes push-to-talk users sign in to the MCPTT app through your identity provider.

## Prerequisites

- **Push-to-talk**: [enabled](https://docs.ellanetworks.com/ims/how_to/enable_push_to_talk/index.md).
- **Identity provider**: an OpenID Connect provider, reachable over HTTPS from Ella IMS and from the phones.

## 1. Configure the identity provider

1. Create a public client with PKCE (S256) and the redirect URI `com.ellanetworks.mcptt:/oauth2redirect`.
1. Create a scope `3gpp:mc:ptt_service`.
1. Add the claims `scope`, `client_id`, `mcptt_id`, and an `aud` that names Ella IMS to the access tokens.
1. Add the claim `mcptt_id` to the ID tokens.
1. Set each user's `mcptt_id` to their MCPTT ID in Ella IMS.

## 2. Configure Ella IMS

In the UI, go to **Push-to-Talk** > **Settings** > **Sign-in**.

1. Click **Edit**, set these fields, and click **Update**:

   | Field              | Value                                                          |
   | ------------------ | -------------------------------------------------------------- |
   | **Issuer URL**     | The identity provider's issuer                                 |
   | **Client IDs**     | The client ID of the MCPTT app                                 |
   | **Audience**       | The `aud` of the access tokens                                 |
   | **CA certificate** | Only if a private CA signs the identity provider's certificate |

1. Turn on **Enabled** and click **Enable**.

## 3. Sign in on each phone

In the MCPTT app:

1. Go to **Settings** > **Account**, set **Identity provider** to the issuer URL and **Identity provider client ID** to the client ID, and tap **Save**.
1. Wait for the home screen to show **Registered. Sign in to use push to talk.**
1. Tap **Sign in** and sign in at the identity provider.

The app shows **Registered**, and **Settings** > **Account** > **MCPTT ID** shows the user's MCPTT ID. Until the user signs in, **Push-to-Talk** > **Clients** shows the phone as **Not signed in**.

After you change the sign-in settings in Ella IMS, tap **Sign in** again on each phone that shows **The MCPTT server refused your sign-in. Sign in again.**
