---
description: What Ella IMS encrypts on disk, where its encryption key lives, and what that protects against.
---

# Encryption at Rest

Ella IMS encrypts its own secrets before writing them to disk.

## What is encrypted

| Encrypted | Not encrypted |
| --- | --- |
| The keys that sign logins and join nodes, and the single sign-on secrets | Phone numbers, identities, registrations and call records: Ella IMS searches and routes on them |
| | Captured SIP messages: a diagnostic, deleted after their retention |
| | Passwords and tokens: stored as hashes, never readable |

## The encryption key

One key protects everything, on every node of a cluster. It lives in one of two places:

- **A key file.** On a snap, Ella IMS creates it next to the database. On Kubernetes, it comes from a Secret that the chart generates, or that you create.
- **An HSM.** The key never leaves the device. See [Use an HSM](../how_to/use_an_hsm.md).

## Backups

Secrets in a backup are encrypted, and the backup never holds the key. Without the key, a backup cannot be restored: keep a copy of it, apart from the backups. Users, settings and call records in a backup are not encrypted. See [Back Up and Restore](../how_to/back_up_and_restore.md).

## Locked nodes

A node that cannot use the key when it starts, because its HSM is unplugged or its key file is wrong, is locked. It stays in the cluster, keeps its copy of the data and keeps serving phones, but refuses logins. It unlocks on its own once the key is back.

A running node keeps its keys in memory: a key file or HSM that is briefly unavailable does not stop it.

## Rotating and changing the key

- [Rotating](../reference/api/encryption.md) creates new keys. Older data is re-encrypted with them in the background, then the old keys are deleted.
- [Changing the key](../how_to/change_the_encryption_key.md), for example from a key file to an HSM, is done one node at a time, without downtime. It also rotates.
