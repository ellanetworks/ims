# Upgrade

## Prerequisites

- Ella IMS installed with [Install](https://docs.ellanetworks.com/ims/how_to/install/index.md) or [Deploy a High Availability Cluster](https://docs.ellanetworks.com/ims/how_to/deploy_ha_cluster/index.md).
- The target release of `ella-ims` available.

## 1. Upgrade

Refresh the snap:

```
sudo snap refresh ella-ims
```

In the directory of `docker-compose.yaml`, pull the new image and restart the container:

```
docker compose pull
docker compose up -d
```

1. Upgrade the chart:

   ```
   helm upgrade ella-ims oci://ghcr.io/ellanetworks/charts/ella-ims --version <version> --namespace ella -f values.yaml
   ```

1. Wait for the rollout:

   ```
   kubectl rollout status statefulset/ella-ims -n ella
   ```

Repeat these steps for each node:

1. On that host, refresh the snap:

   ```
   sudo snap refresh ella-ims
   ```

1. On the leader's **Cluster** page, wait for the node to return to **Healthy**.

1. Upgrade the chart:

   ```
   helm upgrade ella-ims oci://ghcr.io/ellanetworks/charts/ella-ims --version <version> --namespace ella -f values.yaml
   ```

1. Wait for the rollout:

   ```
   kubectl rollout status statefulset/ella-ims -n ella
   ```

## 2. Verify

Check the running version in the UI's top bar.

On the leader's **Cluster** page, confirm:

- Every node's **Version** column shows the target release.
- Every node is **Healthy** and its **Drain** column shows **Active**.

## From v0.0.3 or earlier to v0.0.4

Ella IMS v0.0.4 does not start on a database of an earlier version, and does not restore its backups. Reinstall it.

1. Note the settings, users, SIP trunks, MCPTT users and groups, and single sign-on settings to enter again.

1. Remove the old data, and install v0.0.4:

   On each node:

   ```
   sudo snap stop ella-ims.imsd
   sudo rm -rf /var/snap/ella-ims/common/ims.db* /var/snap/ella-ims/common/node.db* /var/snap/ella-ims/common/sip_messages.db* /var/snap/ella-ims/common/raft
   sudo snap refresh ella-ims --channel=0.0/stable
   sudo snap start ella-ims.imsd
   ```

   In the directory of `docker-compose.yaml`:

   ```
   docker compose down -v
   docker compose pull
   docker compose up -d
   ```

   ```
   helm uninstall ella-ims --namespace ella --wait
   kubectl delete pvc -n ella -l app.kubernetes.io/name=ella-ims
   helm install ella-ims oci://ghcr.io/ellanetworks/charts/ella-ims --version 0.0.4 --namespace ella -f values.yaml
   ```

1. Initialize Ella IMS, and form the cluster again, as in [Deploy a High Availability Cluster](https://docs.ellanetworks.com/ims/how_to/deploy_ha_cluster/index.md).

1. Enter the settings again.

1. [Back up the encryption key](https://docs.ellanetworks.com/ims/how_to/back_up_and_restore/#back-up-the-encryption-key).
