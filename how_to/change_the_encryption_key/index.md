# Change the Encryption Key

This guide replaces the [encryption key](https://docs.ellanetworks.com/ims/explanation/encryption_at_rest/index.md) of a running Ella IMS deployment.

## 1. Create the new key

```
openssl rand -base64 32 > encryption-new.key
```

Copy it to every node.

## 2. Switch each node

On each node, one at a time:

1. On the **Cluster** page, drain the node.

1. Keep the current key as the previous key, and install the new one:

   ```
   sudo mv /var/snap/ella-ims/common/encryption.key /var/snap/ella-ims/common/encryption-previous.key
   sudo install -m 0600 encryption-new.key /var/snap/ella-ims/common/encryption.key
   ```

1. Add to `/var/snap/ella-ims/common/ims.yaml`:

   ```
   encryption:
     previous_key:
       file:
         path: /var/snap/ella-ims/common/encryption-previous.key
   ```

1. Restart the node:

   ```
   sudo snap restart ella-ims.imsd
   ```

1. On the **Cluster** page, resume the node.

Delete `encryption-new.key`.

## 3. Verify

Once every node runs with the new key, the leader logs the audit event `retire_cluster_key`:

```
sudo snap logs -n all ella-ims.imsd | grep retire_cluster_key
```

## 4. Remove the previous key

On each node, one at a time:

1. On the **Cluster** page, drain the node.

1. Remove the `encryption` block from `ims.yaml`.

1. Restart the node:

   ```
   sudo snap restart ella-ims.imsd
   ```

1. On the **Cluster** page, resume the node.

1. Move `encryption-previous.key` off the node. Keep it as long as you keep backups taken before the change.

Node `<n>`'s pod is `ella-ims-<n>`. On a standalone deployment, it is `ella-ims-0`.

To restart a node:

1. On the **Cluster** page, drain the node.

1. Restart its pod:

   ```
   kubectl -n ella delete pod ella-ims-<n>
   kubectl -n ella wait --for=condition=Ready pod/ella-ims-<n> --timeout=10m
   ```

1. On the **Cluster** page, resume the node.

## 1. Keep the current key as the previous key

```
kubectl -n ella get secret ella-ims-encryption -o jsonpath='{.data.key}' | base64 -d > encryption-previous.key
kubectl -n ella create secret generic ella-ims-encryption-previous --from-file=key=encryption-previous.key
helm upgrade ella-ims oci://ghcr.io/ellanetworks/charts/ella-ims --version <current-version> --namespace ella --reuse-values \
  --set encryption.previousSecretName=ella-ims-encryption-previous
```

Restart each node, one at a time.

## 2. Replace the key

```
kubectl -n ella create secret generic ella-ims-encryption --from-literal=key="$(openssl rand -base64 32)" \
  --dry-run=client -o yaml | kubectl apply -f -
```

Restart each node, one at a time.

## 3. Verify

Once every node runs with the new key, the leader logs the audit event `retire_cluster_key`:

```
kubectl -n ella logs -l app.kubernetes.io/name=ella-ims --tail=-1 | grep retire_cluster_key
```

## 4. Remove the previous key

```
helm upgrade ella-ims oci://ghcr.io/ellanetworks/charts/ella-ims --version <current-version> --namespace ella --reuse-values \
  --set encryption.previousSecretName=
```

Restart each node, one at a time.

Delete the Secret:

```
kubectl -n ella delete secret ella-ims-encryption-previous
```

Keep `encryption-previous.key` as long as you keep backups taken before the change.
