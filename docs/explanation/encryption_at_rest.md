---
description: What Ella IMS encrypts on disk, where its encryption key lives, and what that protects against.
---

# Encryption at Rest

Ella IMS encrypts its own secrets before writing them to disk. Encryption is always on, and needs no action.

## What is encrypted

- The key that signs logins and the key that joins nodes
- The single sign-on client secret, and the key that seals its login cookie

## The encryption key

One key protects everything, on every node of a cluster. It lives in one of two places:

- **A key file.** On a snap, binary or Docker install, Ella IMS creates it next to the database. On Kubernetes, it comes from a Secret, which the chart creates unless you give one.
- **An HSM.** The key never leaves the device. See [Use an HSM](../how_to/use_an_hsm.md).

## Backups

Secrets in a backup are encrypted, and the backup never holds the key. Without the key, a backup cannot be restored: keep a copy of it, apart from the backups.

## Locked nodes

A node that cannot use the key when it starts, because its HSM is unplugged or its key file is wrong, is locked. It stays in the cluster but hands over the leadership, and refuses logins. Registrations and calls keep working. It unlocks on its own once the key is back, and shows as **Locked** on the **Cluster** page until then.

## Rotating and changing the key

Ella IMS encrypts secrets with data keys that it creates and stores in its database, locked by the encryption key.

- [Rotating](../reference/api/encryption.md) replaces the data keys. The encryption key stays the same. The secrets are re-encrypted, then the old data keys are deleted.
- [Changing the key](../how_to/change_the_encryption_key.md) replaces the encryption key, for example after a node is compromised. It is done one node at a time, without downtime, and also rotates the data keys.
