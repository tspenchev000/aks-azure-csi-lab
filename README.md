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
