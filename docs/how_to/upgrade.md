---
description: Upgrade Ella IMS to the next release, on a standalone node or a high-availability cluster.
---

# Upgrade

## Prerequisites

- Ella IMS installed with [Install](install.md) or [Deploy a High Availability Cluster](deploy_ha_cluster.md).
- The target release of `ella-ims` available.

## 1. Upgrade

=== "Standalone"

    === "Snap"

        Refresh the snap:

        ```shell
        sudo snap refresh ella-ims
        ```

    === "Docker"

        In the directory of `docker-compose.yaml`, pull the new image and restart the container:

        ```shell
        docker compose pull
        docker compose up -d
        ```

    === "Kubernetes"

        1. Upgrade the chart:

            ```shell
            helm upgrade ella-ims oci://ghcr.io/ellanetworks/charts/ella-ims --version <version> --namespace ella -f values.yaml
            ```

        2. Wait for the rollout:

            ```shell
            kubectl rollout status statefulset/ella-ims -n ella
            ```

=== "High Availability"

    === "Snap"

        Repeat these steps for each node:

        1. On that host, refresh the snap:

            ```shell
            sudo snap refresh ella-ims
            ```

        2. On the leader's **Cluster** page, wait for the node to return to **Healthy**.

    === "Kubernetes"

        1. Upgrade the chart:

            ```shell
            helm upgrade ella-ims oci://ghcr.io/ellanetworks/charts/ella-ims --version <version> --namespace ella -f values.yaml
            ```

        2. Wait for the rollout:

            ```shell
            kubectl rollout status statefulset/ella-ims -n ella
            ```

## 2. Verify

=== "Standalone"

    Check the running version in the UI's top bar.

=== "High Availability"

    On the leader's **Cluster** page, confirm:

    - Every node's **Version** column shows the target release.
    - Every node is **Healthy** and its **Drain** column shows **Active**.

## From v0.0.3 or earlier to v0.0.4

Ella IMS v0.0.4 does not start on a database of an earlier version, and does not restore its backups. Reinstall it.

1. Note the settings, users, SIP trunks, MCPTT users and groups, and single sign-on settings to enter again.

2. Remove the old data, and install v0.0.4:

    === "Snap"

        On each node:

        ```shell
        sudo snap stop ella-ims.imsd
        sudo rm -rf /var/snap/ella-ims/common/ims.db* /var/snap/ella-ims/common/node.db* /var/snap/ella-ims/common/sip_messages.db* /var/snap/ella-ims/common/raft
        sudo snap refresh ella-ims --channel=0.0/stable
        sudo snap start ella-ims.imsd
        ```

    === "Docker"

        In the directory of `docker-compose.yaml`:

        ```shell
        docker compose down -v
        docker compose pull
        docker compose up -d
        ```

    === "Kubernetes"

        ```shell
        helm uninstall ella-ims --namespace ella --wait
        kubectl delete pvc -n ella -l app.kubernetes.io/name=ella-ims
        helm install ella-ims oci://ghcr.io/ellanetworks/charts/ella-ims --version 0.0.4 --namespace ella -f values.yaml
        ```

3. Initialize Ella IMS, and form the cluster again, as in [Deploy a High Availability Cluster](deploy_ha_cluster.md).

4. Enter the settings again.

5. [Back up the encryption key](back_up_and_restore.md#back-up-the-encryption-key).
