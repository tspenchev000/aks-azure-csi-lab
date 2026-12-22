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
| `iac/k8s/` | Storage classes, a storage test pod, the Envoy Gateway setup, and a namespace with edit access for one user |
| `build/` | Dockerfile, image publish script and Helm chart for goapp |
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

## Before you use it

- This is a lab, not a production setup. The jump VM accepts SSH with a password, so
  set `sshSourceAddressPrefix` to your own address when you deploy `iac/network-infra.bicep`.
- It creates billed Azure resources. Both storage classes use `Retain`, so disks and shares remain,
  and cost money, after their claims are deleted.
- The host name `goapp.cilium.zoroto.net`, its certificate and the image `zorotonet/simple-web-go`
  belong to this lab. Replace them in `build/helm/values.yaml`, `build/publish.ps1` and the commands
  in `iac/`.

## License

[MIT](LICENSE)
