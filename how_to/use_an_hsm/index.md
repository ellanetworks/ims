# Use an HSM

This guide keeps the [encryption key](https://docs.ellanetworks.com/ims/explanation/encryption_at_rest/index.md) on a hardware security module (HSM), on a new installation. It uses a YubiHSM 2. See the [validated HSMs](https://docs.ellanetworks.com/ims/reference/system_reqs/#hsms).

## Prerequisites

- Ella IMS installed from the binary, from source, with Docker or on Kubernetes, and never started. The snap cannot load an HSM's library.
- The HSM's PKCS#11 library installed.
- An RSA 3072 key labelled `ella-ims` on the HSM. In a cluster, the same key on every node's HSM.

Do the following steps on every node.

## 1. Store the HSM PIN

Store the HSM's PIN in a file that Ella IMS can read:

```
echo -n '0001password' | sudo install -D -m 0600 /dev/stdin /etc/ella-ims/hsm.pin
```

Replace `0001password` with your PIN.

## 2. Configure Ella IMS to use the HSM

Add the `encryption` block to `ims.yaml`:

```
encryption:
  key:
    type: pkcs11
    pkcs11:
      library: /usr/lib/x86_64-linux-gnu/pkcs11/yubihsm_pkcs11.so
      token_label: YubiHSM
      pin_file: /etc/ella-ims/hsm.pin
      key_label: ella-ims
      mechanism: rsa-oaep
```

## 3. Configure the HSM's library

Configure the library as its vendor documents. For a YubiHSM 2 on USB:

```
echo "connector = yhusb://" | sudo tee /etc/ella-ims/yubihsm_pkcs11.conf
```

Start Ella IMS with `YUBIHSM_PKCS11_CONF=/etc/ella-ims/yubihsm_pkcs11.conf` in its environment.

## 4. Verify

Ella IMS logs `encryption keys unlocked`, with the HSM key in `key`, such as `ella-ims/eb17800de3a5eb9f`.
