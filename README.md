<p align="center">
  <img src="docs/logo.svg" alt="argocd-extension-keda logo" width="120">
</p>

<h1 align="center">argocd-extension-keda</h1>

<p align="center">Why does this application run the number of pods it runs? KEDA and HPA autoscaling, explained inside the Argo CD UI.</p>

> Community project, not affiliated with the Argo or KEDA projects. See [Local environment](#local-environment) to try it without a release.

![Autoscaling page](docs/screenshots/global.png)

For every ScaledObject, ScaledJob and plain HorizontalPodAutoscaler of an application, the extension answers:

- **Why this many pods?** Every trigger with its value, its target and the pods it asks for, and which one decides.
- **Why doesn't it scale?** An unreadable trigger with KEDA's own error message, missing credentials, a missing workload, the maximum reached, a forgotten pause.
- **Does Git fight the autoscaler?** A manifest that sets `spec.replicas` next to an autoscaler makes Argo CD and the HPA undo each other's changes. The extension finds these and gives the YAML that ends it.

It is read only. It never scales, pauses or changes anything.

## What it shows

- **Status panel** item on every application: the worst state and the reason. Click it for a flyout with every autoscaler.
- **"Autoscaling" application view** (arrows icon in the view switcher): per autoscaler a gauge of its pods, the pods over the last hours, and the pods each trigger asks for. Problems open to their cause and fix; trigger settings, events and conditions are under *Details*.
- **"Autoscaling" tab** on ScaledObjects, ScaledJobs, HPAs, Deployments, StatefulSets and Argo Rollouts.
- **"Autoscaling" page** in the left navigation, a dashboard across every application the user can see: how many autoscalers are broken, what is wrong most often, the pods over time, and a gauge for each autoscaler that needs attention. Filter by cluster, project, application, namespace and state, or click a part of a chart. Filters are kept in the URL (`?kda-level=critical`), so a filtered view can be shared.

| Git against the autoscaler | At the maximum, resource tab |
| --- | --- |
| ![Conflict](docs/screenshots/conflict.png) | ![Resource tab](docs/screenshots/resource-tab.png) |
| **Broken trigger, missing credentials** | **Dark theme** |
| ![Failing](docs/screenshots/failing.png) | ![Dark theme](docs/screenshots/dark.png) |

### States

| State | Meaning |
| --- | --- |
| Failing | A trigger can't be read, its TriggerAuthentication or the workload doesn't exist, or the HPA can't compute a metric. |
| Fallback | KEDA can't read a trigger and holds `spec.fallback.replicas`. |
| Conflict | Git sets the replicas too, or a second autoscaler scales the same workload. |
| At maximum | The maximum holds back the number of pods. |
| Paused | By the annotation `autoscaling.keda.sh/paused` or `paused-replicas`. |
| Starting | KEDA has not processed it yet. |
| Asleep | No trigger is active. |
| Working | Follows its triggers. |

An application shows the worst state of its autoscalers.

### Replicas in Git

| Manifest in Git | Argo CD | Result |
| --- | --- | --- |
| no `spec.replicas` | | fine |
| sets it | self-heal on | Conflict: Argo CD sets it back after every scaling |
| sets it | self-heal off | Conflict: OutOfSync, and every sync sets it back |
| sets it | `ignoreDifferences` on `/spec/replicas` | a warning: a sync still applies it |
| sets it | `ignoreDifferences` and `RespectIgnoreDifferences=true` | fine |

`ignoreDifferences` is read from the Application and from `argocd-cm` (`resource.customizations.ignoreDifferences.*`).

Where the answer comes from: with client-side apply, from the manifest kubectl leaves on the workload (`last-applied-configuration`). With server-side apply the workload does not reliably tell, so the UI looks it up in Argo CD's desired manifests with the user's own rights.

### How to read the numbers

- **"Asks for" is recalculated** from the values in the HPA's status, the way the HPA does it (10% tolerance, rounded up). The HPA also looks at pods that are not ready yet and at its scaling behavior, so the real decision can differ for a while.
- **No values at zero pods.** The HPA is off then, and KEDA does not publish what it measures.
- **ScaledJobs have no values** either, as no HPA is involved. Their running Jobs are counted.
- **The graphs go back 3 hours at most**, and not further than the last start of the backend: it remembers the pods it saw in memory. They follow the HPA, which counts every 15 seconds, so shorter swings can be missed.
- **Events last about an hour** in Kubernetes.

## How it works

```
browser ──► argocd-server ──(proxy extension, RBAC checked)──► keda-argocd-backend ──► Kubernetes API
            /extensions/keda/api/v1/status                      reads Application + autoscalers
```

The backend reads the `Application` named in the `Argocd-Application-Name` header and returns the autoscalers that it deploys, and those deployed elsewhere that scale one of its workloads. The global page makes one call per application (at most 8 at a time), so Argo CD's per-application RBAC decides what each user sees.

ScaledObjects, ScaledJobs, HPAs and the names of TriggerAuthentications are kept in memory (one list and one watch per type and cluster; remote clusters are watched from the first request until 30 minutes after the last). Workloads, events and Jobs are read when needed and kept for 10 seconds.

Trigger metadata is shown to everyone who may see the application. Values whose key looks like a credential, and user names and passwords in URLs, are hidden. Autoscaler Secrets are never read; the legacy remote-cluster mode reads Argo CD cluster Secrets as described below.

## Installation

Requires Argo CD with [proxy extensions](https://argo-cd.readthedocs.io/en/stable/developer-guide/extensions/proxy-extensions/) and Kubernetes with `autoscaling/v2`. KEDA is optional: without it, plain HPAs are shown.

For release v0.1.2 (the links work after it is published):

1. Install the backend into the Argo CD namespace:
   ```bash
   kubectl apply -k "https://github.com/d9705996/argocd-extension-keda//deploy?ref=v0.1.2"
   ```
2. Merge [`deploy/argocd-values.yaml`](deploy/argocd-values.yaml) into your Argo CD Helm values. It enables the proxy, adds the RBAC rule `extensions, invoke, keda` and installs the UI bundle.

### Backend settings

| Variable | Default | |
| --- | --- | --- |
| `ALLOWED_CLUSTER_URLS`, `ALLOWED_CLUSTER_NAMES` | `https://kubernetes.default.svc`, `in-cluster` | How destinations name the cluster the backend runs in |
| `REMOTE_CLUSTERS` | `false` | Read applications on other clusters, see below |
| `ARGOCD_NAMESPACE` | `argocd` | Where `argocd-cm` and the cluster secrets are |
| `CLUSTER_CONFIGMAP_NAMESPACE` | unset | Read remote cluster configuration from ConfigMaps in this namespace instead of cluster Secrets |
| `CACHE` | `true` | `false` lists on every request instead of watching |
| `ALLOWED_EXEC_COMMANDS` | see `deploy/backend.yaml` | Credential plugins remote clusters may use |

### Remote clusters

For applications on other clusters, set `REMOTE_CLUSTERS=true` and choose one of the following configuration sources:

- **ConfigMaps:** Set `CLUSTER_CONFIGMAP_NAMESPACE` to a dedicated namespace and grant the backend ServiceAccount `list` access to ConfigMaps in that namespace. Label each ConfigMap `keda.argocd-extension.io/cluster: "true"` and set its `data.name`, `data.server`, and `data.config` fields to the cluster name, API URL, and Argo CD-compatible JSON configuration respectively. Use only non-secret authentication configuration such as a workload-identity credential plugin and public CA data. Protect write access to these ConfigMaps: they control the backend's remote endpoints and authentication configuration. This mode does not read or require access to cluster Secrets.
- **Legacy Secrets:** Apply [`deploy/remote-clusters.yaml`](deploy/remote-clusters.yaml) without setting `CLUSTER_CONFIGMAP_NAMESPACE`. The backend uses Argo CD's cluster Secrets. Kubernetes cannot restrict Secret listing by label, so this grants access to every Secret in the Argo CD namespace, not just cluster Secrets.

Images built from this version include Argo CD's `argocd-k8s-auth` plugin for EKS, GKE and AKS. The backend's service account also needs a cloud identity authorized to read the remote clusters, and the corresponding Kubernetes read permissions. The plugin adds approximately 265 MB to the image. Release v0.1.1 does not include it: for that release, build the image with `backend/Dockerfile.cloud-auth`. Other credential plugins must be installed separately.

## Local environment

Needs Docker, minikube, kubectl, helm and Node.js (on Windows, run the scripts from Git Bash). Creates its own minikube profile `keda-ext` and leaves your current context alone.

```bash
bash hack/up.sh            # KEDA, Argo CD, the extension and demo applications
bash hack/port-forward.sh  # http://localhost:8080
bash hack/backend.sh       # rebuild and redeploy the backend (runs the tests)
bash hack/ui.sh            # rebuild and reload the UI
bash hack/remote.sh        # optional: a second cluster "edge", with remote clusters turned on
bash hack/down.sh          # delete it all
```

| Demo application | Shows |
| --- | --- |
| `orders` | Redis queue with more work than the maximum allows: *At maximum* |
| `mailer` | a working cron trigger, and a worker scaled to zero |
| `checkout` | an unreachable Prometheus with a fallback, and a Kafka trigger without its credentials |
| `guestbook` | `replicas: 1` in Git and self-heal against a ScaledObject: *Conflict* |
| `helm-guestbook` | the same with server-side apply |
| `reports` | a forgotten pause, and a running ScaledJob |
| `web` | a plain HPA on CPU |
| `static` | no autoscaler |
| `edge-sensors`, `edge-guestbook` | applications on the remote cluster (`hack/remote.sh`) |

## Releasing (maintainers)

1. Run **Prepare release** from the default branch in GitHub Actions, providing a
   version such as `v1.2.3` or `v1.2.3-rc.1`. Review and merge the generated PR.
   If the intended version is already present, no PR is needed.
2. Tag the merged commit and push the tag:
   ```bash
   git tag v1.2.3 <merged-commit>
   git push origin v1.2.3
   ```
3. The release workflow checks that the tag matches the deployment and UI
   versions, runs the checks, publishes the `extension-keda.tar` and
   `checksums.txt` assets and pushes the backend image for `linux/amd64` and
   `linux/arm64`. Stable releases also update the image's `latest` tag;
   prereleases do not. Publish stable releases in order, one at a time, to avoid
   moving `latest` backwards. GitHub generates the release notes.

The workflows need permission to write repository contents and packages. Enable
Actions to create pull requests in the repository settings and make the GHCR
package public after its first publication. A PR created with `GITHUB_TOKEN`
requires someone with write access to approve its CI workflow runs. Tags must
point to commits on the default branch.

If publication fails, inspect the workflow before retrying. An image may
already have been pushed. If a draft release was left behind, delete that draft
and rerun the failed workflow; do not delete a published release to retry.
Release tags and image tags should not be reused for different commits.

For a local build, run `bash hack/release.sh v1.2.3`; add `--push` to push the
image using an existing Docker login. The version must match the checked-out
manifests. To replace the bundled plugin with a different Argo CD version,
use `backend/Dockerfile.cloud-auth` or pass `ARGOCD_VERSION` when building
`backend/Dockerfile`.

## License

[Apache License 2.0](LICENSE)
