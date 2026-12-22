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

Tests whether two pods appending to the same file on the NFS share lose or mix up lines. NFS does
not promise that appends from different clients are atomic, so this is the test.

`GET /stress` on a goapp pod starts writing 1000 numbered lines to `/log/stress.log`, one every
500 to 1000 ms, which takes about 12 minutes. A second call during a run only reports progress.
The chart runs two goapp replicas and a separate `log-shell` pod that mounts only the share.

Call each replica directly, from its own `shell` container, because the Service would send both
requests to a random pod:

```bash
NS=simple-go
kubectl exec -n $NS deploy/simple-go-depl-log-shell -- rm -f /log/stress.log   # start clean
for p in simple-go-depl-0 simple-go-depl-1; do
  kubectl exec -n $NS $p -c shell -- wget -qO- http://localhost:8080/stress
done
```

Both runs are finished when each pod has logged "done". Do not call `/stress` to check: after a
run ends, a new call starts another one.

```bash
kubectl logs -n $NS simple-go-depl-0 -c goapp | grep stress   # the same for simple-go-depl-1
```

Then check the file:

```bash
kubectl exec -it -n $NS deploy/simple-go-depl-log-shell -- sh
wc -l stress.log                                              # 2000
cut -d' ' -f2,3 stress.log | sort | uniq -c                   # 1000 for each pod
grep -vcE '^[^ ]+ [^ ]+ run=[0-9T]+ seq=[0-9]{4}/1000$' stress.log   # damaged lines: 0
cut -d' ' -f2- stress.log | sort | uniq -d | wc -l            # duplicates: 0
```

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
