# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Purpose

`aks-azure-csi-lab` tests the Azure Disk (ReadWriteOnce) and Azure Files NFS (ReadWriteMany) CSI drivers on a private AKS cluster. goapp is only the workload that mounts the volumes. The root `README.md` has the overview.

What was built, and why it is the way it is:

- **Storage**: two storage classes, both `Retain`. NFS uses a pre-created premium account behind a private endpoint, because with a service endpoint the file driver tries to change the VNet's subnets, which it is not allowed to do.
- **Workload**: goapp was changed from a Deployment to a StatefulSet when the volumes were added.
- **Ingress**: moved from the Azure gateway add-on (Application Gateway for Containers) to Envoy Gateway. The add-on's templates remain, switched off.
- **Outside access**: HTTPS goes through the jump VM, which needed the two security rules described under Infrastructure.
- **Logging**: a shared NFS log file lost lines (see Storage), so logs now go to standard output and Container insights sends them to Log Analytics.
- **Cluster users**: `iac/k8s/user-to-project.yaml` gives one user edit access to a namespace, and `tests/new-user.txt` is a manual test of client certificate sign-in. The AKS template does not enable Entra ID, so the user name in the RoleBinding must match the certificate's CN.

## Layout

- `goapp/`: a Go web server (Go 1.26+, standard library plus the OpenTelemetry SDK). It is its own module, so run Go commands from inside `goapp/`.
- `build/`: the Dockerfile, the publish script and the Helm chart that deploys goapp.
- `iac/`: Bicep templates for the Azure network, a private AKS cluster and its storage. `iac/README.md` has the provisioning steps and their order, and `iac/greenfield.md` a full delete and redeploy.
- `tests/`: manual test notes, not run by any tool.
- `nogit/`: local certificates and keys, ignored by git. Never commit them or print their contents. The repository is meant to be public, so keep subscription IDs and other private values out of tracked files too.

## Commands

From `goapp/`:

```
go run .                              # serve on http://localhost:8080
go run . -addr localhost:9000         # use another address
go build                              # build the executable
go test ./...                         # run all tests
go test -run TestPages//about ./...   # run a single test
go vet ./... && gofmt -l .            # lint
```

Windows checkouts have CRLF line endings, so there `gofmt -l` lists files that are correctly formatted. In Bash, check the content only:

```
for f in *.go; do tr -d '\r' < $f | gofmt -d; done
```

From the repository root:

```
docker build -f build/Dockerfile goapp        # the build context is goapp/
helm lint build/helm
helm template test build/helm                 # render the manifests
az bicep build --file iac/<name>.bicep --stdout   # validate a template
build/publish.ps1                             # PowerShell: build and push the next 0.1.x image to Docker Hub
python3 build/cleanup-tags.py zorotonet/simple-web-go --dry-run   # list the old image tags the cleanup would delete
```

## goapp

- `main.go` handles flags, timeouts and graceful shutdown. `server.go` has the routes, handlers and in-memory notes, which are lost on restart.
- Each page is `templates/layout.html` plus a template that defines `content`. `templates/` and `static/` are embedded at build time, so restart the server to see changes to them.
- To add a page: create its template, add its name to the list in `newServer`, add a route in `routes`, and add a nav link in `layout.html`.
- Static files are routed individually, so a new one needs its own route.
- `stress.go` serves `GET /stress`, which appends numbered lines to `stress-<pod name>.log` in the directory named by `STRESS_DIR`, in the background, one run at a time per pod. `count`, `min` and `max` in the query string set the number of lines and the delay between them. If `STRESS_DIR` is unset, `/stress` is a 404. The root `README.md` has the test steps.
- Every pod writes only its own files on the NFS share. Appends from pods on different nodes to one file overwrite each other, because each node caches the file and its size: a test with one shared `stress.log` lost most lines. Merge per-pod files when reading (`sort -m`).
- `GET /stress-stdout` does the same as `/stress` but writes JSON lines (`log/slog`) to standard output, for the log collection test. goapp's own messages go to standard error.
- `-env` (default from `GOAPP_ENV`, else `dev`) is `dev`, `uat` or `prod`; anything else stops the start.
- `vault.go` serves `GET /secrets`: it signs in to Vault with the token file in `VAULT_JWT_FILE` as the role `go-<env>` and reads `secret/<env>`, on every request. Without `VAULT_ADDR` the page is a 404. Only the on-prem cluster uses it: repository `k8s-onprem` has the Vault side (`ansible/roles/vault`) and the manifests (`argocdk8s/`), with the image `zorotonet/goargo` built from this source.
- `metrics.go` serves request durations and a few Go values for Prometheus at `/metrics` on the port in `METRICS_ADDR`, separate from the pages. Without it, nothing is measured. Only the on-prem cluster sets it. The metric names follow OpenTelemetry; the dashboard in `k8s-onprem` depends on them. Label values must come from a small fixed set, never from the URL.
- `tracing.go` sends an OpenTelemetry trace of every request except the probes, with the calls to Vault in it, when `OTEL_EXPORTER_OTLP_ENDPOINT` is set. Only the on-prem cluster sets it. The tracing layer must stay outside `metrics.measure`: it copies the request, and both read the route that the mux writes into it. Trace headers of visitors are ignored on purpose.
- `delay.go` makes every page wait a random time in the range `RESPONSE_DELAY`, such as `1ms-1000ms`, as test data for the metrics and traces. The probes and the style sheet do not wait. Only `dev` of the on-prem cluster sets it. It must stay inside `metrics.measure`, so that the delay is measured.
- `requestlog.go` appends every requested URL except the probes to the file named by the `REQUEST_LOG` environment variable, which the Helm chart sets. If it is unset, nothing is logged.

## Deployment

- GitHub Actions (`.github/workflows/`): `ci.yml` runs the commands above on every push and pull request. Pushing a tag `v<version>` runs `publish.yml`, which needs that version in `build/VERSION`, `image.tag` and `appVersion` first, pushes the image and then runs `cleanup.yml`. The cleanup keeps the newest 8 version tags and the deployed one. Docker Hub secrets live in the GitHub environment `release`. Actions are pinned to commit SHAs, with the version in a comment. CI checks out LF line endings, so `gofmt -l` works there as is.
- `publish-goargo.yml` publishes the same source as `zorotonet/goargo:<version>` when a tag `goargo-v<version>` is pushed. Its versions are independent of `build/VERSION`.
- `publish.ps1` only updates `build/VERSION`. To deploy the new image, also set `image.tag` in `build/helm/values.yaml` and `appVersion` in `Chart.yaml`.
- goapp runs as a StatefulSet, because each pod needs its own ReadWriteOnce disk at `/data`. All pods share one ReadWriteMany volume at `/log`. goapp does not use `/data` yet.
- The chart runs two replicas for the stress test, and a `log-shell` Deployment (busybox) that mounts only `/log`, for reading the stress files (`logShell` in `values.yaml`).
- The container runs as non-root user 65532 (distroless, no shell). The chart's `fsGroup` must match it. For a shell, the chart adds a busybox `shell` container with the same user and mounts (`shell.enabled`).
- The storage class names in `build/helm/values.yaml` must match `iac/k8s/storage-classes.yaml`. That file has placeholders and cannot be applied as is; see `iac/README.md`.

## Infrastructure

- The templates deploy to two resource groups: `network-infra.bicep` to `rg-<project>-<locationShort>-infra`, and the AKS and storage templates to `rg-<project>-<locationShort>`. They find each other's resources by names built from `project` and `locationShort`, so a renamed resource must be changed in every template that uses it.
- Container logs go to Log Analytics: `aks-monitoring.bicep` creates the workspace (`log-<project>-<locationShort>`) and the data collection rule (`dcr-ci-...`), which filters by namespace. `aks-alb-managed.bicep` turns on the `omsagent` add-on (the `ama-logs` agent, signed in with managed identity) and associates the rule, unless `monitoringEnabled=false`; so deploy the monitoring template before the AKS template. The table is `ContainerLogV2`; the root `README.md` has queries.
- Log collection notes, seen on the live cluster: AKS installs the `ama-logs` pods a few minutes after the deployment ends. Lines arrive in about 6 seconds. The namespace filter is not exact (`aks-command` pods are collected too). `KubeEvents` holds only Warning events. In KQL, `missing` is a reserved word, so do not use it as a column name. Query from the shell with `az rest` against `api.loganalytics.io` (README has a `kql` function), because `az monitor log-analytics query` needs an extension that prompts to install.
- `iac/greenfield.md` is the full delete and redeploy, in order, ending with checks of the app and of log collection. When a deployment step, template parameter or chart default changes, update it as well as `iac/README.md`. A deleted Log Analytics workspace is kept for 14 days, and recreating it with the same name, group and region brings it back with its old logs.
- `infraRefs.bicep` and `infraAksNetworkRole.bicep` are modules used by the AKS templates, not deployed on their own.
- The jump VM is also the network gateway. AKS nodes send all outbound traffic through it, so image pulls fail while it is stopped. It forwards inbound port 443 to `subnet-ingress`. Its iptables and routing setup is the cloud-init text in `network-infra.bicep`.
- SSH to the jump VM is allowed only from `sshSourceAddressPrefix`, a required parameter of `network-infra.bicep`. When your address changes, update the `Allow-SSH` rule.
- Forwarded traffic keeps the client's public address as its source, which Azure's default security rules drop. It needs an outbound rule in the jump VM's NSG (`network-infra.bicep`) and `loadBalancerSourceRanges` on the Envoy service, which makes AKS open the node NSG.
- HTTP enters through Envoy Gateway on a fixed address in `subnet-ingress`, set in `iac/k8s/envoy-gateway.yaml`. Apps attach to it with an HTTPRoute. The Azure gateway add-on is off (`azureAlbEnabled`), because its older Gateway API CRDs and its subnet delegation conflict with Envoy.
- The AKS API server is private. Run kubectl through `az aks command invoke`, or from inside the VNet.
