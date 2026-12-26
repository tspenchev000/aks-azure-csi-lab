# aks-azure-csi-lab

A lab for testing the Azure CSI storage drivers on a private AKS cluster, with a small Go web
app as the workload. It was built to try out both kinds of persistent volume:

| StorageClass | CSI driver | Access mode | Backed by | goapp mounts it at |
|---|---|---|---|---|
| `azuredisk-db` | `disk.csi.azure.com` | ReadWriteOnce | Azure Disk, Premium SSD | `/data`, one disk per pod |
| `azurefile-nfs-shared` | `file.csi.azure.com` | ReadWriteMany | Azure Files NFS over a private endpoint | `/log`, one share for all pods |

goapp appends every requested URL to a file in `/log`. It does not write to `/data` yet; use the
`shell` container of its pods to check that disk.

## How it fits together

```
Internet --443--> jump VM (iptables) --> Envoy Gateway (10.237.2.4) --> goapp pods
                                                                          |-- /data  Azure Disk
                                                                          `-- /log   Azure Files NFS
AKS nodes --all outbound traffic--> jump VM --> Internet
```

- The AKS API server is private. The jump VM is the way in, and also the cluster's network gateway.
- The cluster uses Azure CNI Overlay with the Cilium data plane.
- Envoy Gateway terminates TLS and routes to goapp with an HTTPRoute.

## Contents

| Path | What it is |
|---|---|
| `iac/` | Bicep templates for the network, AKS and storage. Start with [iac/README.md](iac/README.md) |
| `iac/greenfield.md` | Delete everything and deploy it again, step by step |
| `iac/aks-monitoring.bicep` | Log Analytics workspace and the rule that collects container logs |
| `iac/k8s/` | Storage classes, a storage test pod, the Envoy Gateway setup, and a namespace with edit access for one user |
| `build/` | Dockerfile, image publish and cleanup scripts, and Helm chart for goapp |
| `.github/workflows/` | GitHub Actions: checks, image publishing and old image cleanup |
| `goapp/` | The Go web server, standard library only |
| `tests/new-user.txt` | Manual test: sign in to the cluster with a client certificate from the Kubernetes CSR API |

## Quick start

Run the app locally (Go 1.25 or later), then open http://localhost:8080:

```bash
cd goapp
go run .
```

Try only the storage, on a cluster deployed as in [iac/README.md](iac/README.md): apply
`iac/k8s/storage-classes.yaml` and then `iac/k8s/example-storage.yaml`, as described under
"Attach the storage to AKS".

## Environments and Vault

goapp runs as `dev`, `uat` or `prod`: `go run . -env uat`, or the environment variable `GOAPP_ENV`.
The default is `dev`. The navigation bar shows the environment.

With `VAULT_ADDR` set, the page `/secrets` shows `db_user` and `db_pass` of that environment, read from
`secret/<env>` in HashiCorp Vault on every request. The pod signs in with its own Kubernetes token
(`VAULT_JWT_FILE`), so it needs no Vault credential. The page is a demonstration: it shows the values
to everyone who can open it.

The chart here doesn't use this. The on-prem cluster in
[k8s-onprem](https://github.com/tspenchev000/k8s-onprem) does: Argo CD deploys the image
`zorotonet/goargo` there, built from the same source. A tag `goargo-v<version>` publishes it:

```bash
git tag goargo-v0.1.1 && git push origin goargo-v0.1.1
```

## Shared log test

Tests writing logs from several pods to the NFS share without losing lines.

The first version had both pods append to one `stress.log`, and most lines were lost: each node
caches the file and its size, so pods on different nodes wrote at the same positions and
overwrote each other. Now every pod writes only its own file, and the files are merged when
read. A file with a single writer loses nothing, however fast it is written.

`GET /stress` on a goapp pod writes numbered lines to `/log/stress-<pod name>.log` in the
background. By default it writes 1000 lines, one every 500 to 1000 ms. The query string changes that:

| Parameter | Default | Meaning |
|---|---|---|
| `count` | `1000` | number of lines, at most 1000000 |
| `min`, `max` | `500ms`, `1s` | random delay between lines, at most `1m`. Give only one for a fixed delay; `min=0` writes as fast as possible |

A pod runs one batch at a time. Calling `/stress` during a run reports its progress; after the run
ends, a call starts a new one. The chart runs two goapp replicas and a separate `log-shell` pod
that mounts only the share.

Call each replica directly, from its own `shell` container, because the Service would send both
requests to a random pod:

```bash
NS=simple-go
kubectl exec -n $NS deploy/simple-go-depl-log-shell -- sh -c 'rm -f /log/stress*.log'   # start clean
for p in simple-go-depl-0 simple-go-depl-1; do
  kubectl exec -n $NS $p -c shell -- wget -qO- "http://localhost:8080/stress?count=100000&min=0&max=5ms"
done
```

A run is finished when its pod logs "done":

```bash
kubectl logs -n $NS simple-go-depl-0 -c goapp | grep stress   # the same for simple-go-depl-1
```

Then check the files. Each line of the `awk` output should show the full count and 0 errors:

```bash
kubectl exec -it -n $NS deploy/simple-go-depl-log-shell -- sh
for f in stress-*.log; do
  awk -v f="$f" '{ split($4, s, "[=/]"); if (s[2] + 0 != NR) bad++ }
    END { print f ": " NR " lines, " bad + 0 " errors" }' "$f"
done
sort -m stress-*.log > /tmp/all.log    # all pods in one log, in time order
wc -l /tmp/all.log
```

An error is a line that is missing, duplicated or out of order. The merged log is in time order to
within the accuracy of the node clocks.

## Logs in Azure Monitor

The usual way to log in Kubernetes is to write to standard output. The container runtime saves
each container's output in files on its node, which `kubectl logs` reads. The node keeps only
the newest part and deletes the files with the pod, so a log agent sends the lines on to a
central store. Here that is Container insights: its agent, `ama-logs`, runs on every node and
sends what the pods in `simple-go` and `envoy-gateway-system` write to a Log Analytics workspace.
There all pods' lines are in one table, `ContainerLogV2`, kept for 30 days. The filter is not
exact: the short-lived pods of `az aks command invoke` (namespace `aks-command`) also show up.

```
goapp stdout --> node log files --> ama-logs agent --> jump VM --> Log Analytics (ContainerLogV2)
```

`iac/README.md`, "Container logs", deploys the workspace and turns on the agent.

### Test

`GET /stress-stdout` works like `/stress`, with the same `count`, `min` and `max`, but writes
JSON lines to standard output instead of a file:

```json
{"time":"2026-12-22T09:12:32.114Z","level":"INFO","msg":"stress","pod":"simple-go-depl-0","run":"20261222T091231","seq":1,"count":1000}
```

```bash
NS=simple-go
for p in simple-go-depl-0 simple-go-depl-1; do
  kubectl exec -n $NS $p -c shell -- wget -qO- "http://localhost:8080/stress-stdout?count=10000&min=0&max=5ms"
done
kubectl logs -n $NS simple-go-depl-0 -c goapp | grep -c '"msg":"stress"'   # what the node still has
```

Lines usually arrive in Log Analytics within 10 seconds; when the agent starts, it also sends
older lines still on the nodes, which takes a few minutes. The workspace stops taking data for the
rest of the day after 1 GB (`dailyQuotaGb` in `aks-monitoring.bicep`), so missing lines after a
very large run can mean that limit rather than a lost line.

### Review

In the Azure portal open the workspace `log-akscsi-itno`, or the AKS cluster, choose **Logs**,
switch the editor to **KQL mode**, and paste one of the queries below as it is.

Or from a Bash shell signed in with `az login`, through the query API, which needs no `az`
extension. `kql` is a shell function defined here, not part of the query language, so don't
paste the `kql '...'` line into the portal; there, paste only the text between the quotes:

```bash
WS=$(az deployment group show -g rg-akscsi-itno -n aks-monitoring --query properties.outputs.workspaceCustomerId.value -o tsv | tr -d '\r')
kql() { az rest --method get --resource https://api.loganalytics.io \
  --url "https://api.loganalytics.io/v1/workspaces/$WS/query" \
  --uri-parameters query="$1" --query 'tables[0].rows' -o tsv; }
kql 'ContainerLogV2 | where TimeGenerated > ago(1h) | summarize count() by PodNamespace, ContainerName'
```

The portal does not show live logs for this cluster, because its API server is private.

### Queries

Did every stress line arrive? One row per run and pod; `lost` and `duplicates` should be 0:

```kusto
ContainerLogV2
| where TimeGenerated > ago(1d) and PodNamespace == "simple-go" and ContainerName == "goapp"
| extend m = parse_json(tostring(LogMessage))
| where tostring(m.msg) == "stress"
| summarize copies = count() by run = tostring(m.run), pod = tostring(m.pod), seq = toint(m.seq), expected = toint(m["count"])
| summarize received = count(), duplicates = countif(copies > 1), expected = max(expected) by run, pod
| extend lost = expected - received
| order by run desc, pod asc
```

The newest goapp output, from both pods:

```kusto
ContainerLogV2
| where TimeGenerated > ago(1h) and PodNamespace == "simple-go" and ContainerName == "goapp"
| project TimeGenerated, PodName, LogSource, LogMessage
| order by TimeGenerated desc
| take 100
```

goapp's own messages, such as "starting server" and errors, which it writes to standard error:

```kusto
ContainerLogV2
| where TimeGenerated > ago(1d) and PodNamespace == "simple-go" and LogSource == "stderr"
| project TimeGenerated, PodName, ContainerName, LogMessage
| order by TimeGenerated desc
```

Lines per second for each pod, as a chart:

```kusto
ContainerLogV2
| where TimeGenerated > ago(1h) and PodNamespace == "simple-go" and ContainerName == "goapp"
| summarize lines = count() by bin(TimeGenerated, 1s), PodName
| render timechart
```

How long lines took to arrive:

```kusto
ContainerLogV2
| where TimeGenerated > ago(1h) and PodNamespace == "simple-go"
| extend delay = ingestion_time() - TimeGenerated
| summarize avg(delay), percentile(delay, 95), max(delay)
```

Requests through Envoy that mention a path, for example `/stress`:

```kusto
ContainerLogV2
| where TimeGenerated > ago(1d) and PodNamespace == "envoy-gateway-system"
| where tostring(LogMessage) has "/stress"
| project TimeGenerated, LogMessage
```

Warnings from Kubernetes, such as crash loops and failed scheduling. Container insights collects
only Warning events, not Normal ones such as pod starts:

```kusto
KubeEvents
| where TimeGenerated > ago(1d) and Namespace == "simple-go"
| project TimeGenerated, Name, Reason, Message
```

Pod restarts, from the pod list that the agent sends every minute:

```kusto
KubePodInventory
| where TimeGenerated > ago(1h) and Namespace == "simple-go"
| summarize restarts = max(PodRestartCount) by Name, Computer
```

## GitHub Actions

| Workflow | Runs on | What it does |
|---|---|---|
| `checks` (`ci.yml`) | every push to `main` and every pull request | `go vet`, `gofmt` and `go test`; `helm lint` and `helm template`; `az bicep build` for every template; a `docker build` without pushing. Needs no secrets |
| `publish image` (`publish.yml`) | a pushed tag `v*.*.*` | runs the checks, makes sure the version is the same in the tag, `build/VERSION`, `image.tag` in `values.yaml` and `appVersion` in `Chart.yaml`, and is not on Docker Hub yet, then pushes `zorotonet/simple-web-go:<version>` and `:latest`, then runs the cleanup |
| `publish goargo` (`publish-goargo.yml`) | a pushed tag `goargo-v*.*.*` | runs the checks, makes sure the version is not on Docker Hub yet, and pushes `zorotonet/goargo:<version>` for the on-prem cluster. No other file holds this version, and old ones are not deleted |
| `cleanup images` (`cleanup.yml`) | after each publish, or by hand from the Actions tab | deletes old version tags from Docker Hub, keeping the newest 8 and the version that `values.yaml` deploys. `latest` is never deleted. A run by hand is a dry run unless you clear the option |

To release a new image:

```bash
# set the version in build/VERSION, build/helm/values.yaml (image.tag) and build/helm/Chart.yaml (appVersion)
git commit -am "Deploy goapp image 0.1.7" && git push
git tag v0.1.7 && git push origin v0.1.7
```

Then deploy it with `helm upgrade` on the jump VM. `build/publish.ps1` still publishes from a PC.

One-time setup, in the repository's **Settings**:

1. In Docker Hub, **Account settings → Personal access tokens**, create a token with the
   **Read, Write, Delete** permission. Delete is needed for the cleanup.
2. **Environments → New environment** named `release`. Optionally add yourself as a required
   reviewer, so every publish and cleanup waits for your approval.
3. In that environment, add the secrets `DOCKERHUB_USERNAME` (`zorotonet`) and `DOCKERHUB_TOKEN`.

Secrets are encrypted, are masked in logs, and are not given to workflows started by pull requests
from forks. Docker Hub has no setting that keeps only the newest tags, so `build/cleanup-tags.py`
deletes them through the API. Check it without deleting anything:

```bash
python3 build/cleanup-tags.py zorotonet/simple-web-go --keep 8 --dry-run
```

## Before you use it

- This is a lab, not a production setup. The jump VM accepts SSH with a password, so
  set `sshSourceAddressPrefix` to your own address when you deploy `iac/network-infra.bicep`.
- It creates billed Azure resources. Both storage classes use `Retain`, so disks and shares remain,
  and cost money, after their claims are deleted. Log Analytics bills per GB received, up to the
  1 GB daily cap. [iac/greenfield.md](iac/greenfield.md) deletes everything and deploys it again.
- The host name `goapp.cilium.zoroto.net`, its certificate and the image `zorotonet/simple-web-go`
  belong to this lab. Replace them in `build/helm/values.yaml`, `build/publish.ps1` and the commands
  in `iac/`.

## License

[MIT](LICENSE)
