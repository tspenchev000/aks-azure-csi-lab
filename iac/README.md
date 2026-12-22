# Provisioning

Run from the repository root in Bash, signed in with `az login`. Your account needs
permission to create role assignments (Owner, or Contributor plus User Access Administrator).

To delete everything and deploy it again in one go, follow `greenfield.md`.

## Once per subscription

```bash
SUBSCRIPTION_ID="<your subscription id>"
az account set --subscription "$SUBSCRIPTION_ID"

# Marketplace terms for the jump VM image
az vm image terms accept --urn resf:rockylinux-x86_64:9-base:latest

# Preview features used by aks-alb-managed.bicep
az feature register --namespace Microsoft.ContainerService --name ManagedGatewayAPIPreview
az feature register --namespace Microsoft.ContainerService --name ApplicationLoadBalancerPreview
# Repeat until both say "Registered", which can take a while:
az feature list --namespace Microsoft.ContainerService -o table \
  --query "[?contains(name, 'ManagedGatewayAPIPreview') || contains(name, 'ApplicationLoadBalancerPreview')].{name:name, state:properties.state}"

for ns in ContainerService Network NetworkFunction ServiceNetworking Storage Compute ManagedIdentity DevTestLab Insights OperationalInsights; do
  az provider register --namespace "Microsoft.$ns"
done
```

## Infrastructure

The network deployment prompts for `adminPassword`, the jump VM password.

```bash
AKS_LOCATION=italynorth
AKS_LOCATION_SHORT=itno
PROJECT=akscsi
SSH_SOURCE="<your public IP>"   # the only address that may SSH to the jump VM
INFRA_RG="rg-$PROJECT-$AKS_LOCATION_SHORT-infra"
AKS_RG="rg-$PROJECT-$AKS_LOCATION_SHORT"
AKS_NAME="aks-$PROJECT-$AKS_LOCATION_SHORT"

az group create --name $INFRA_RG --location $AKS_LOCATION
az group create --name $AKS_RG --location $AKS_LOCATION
az deployment group create --resource-group $INFRA_RG --template-file iac/network-infra.bicep --parameters project=$PROJECT location=$AKS_LOCATION locationShort=$AKS_LOCATION_SHORT cidr="10.237.0.0/20" jumpVmInternalIp="10.237.0.60" sshSourceAddressPrefix="$SSH_SOURCE"
az deployment group create --resource-group "$AKS_RG" --name aks-monitoring --template-file iac/aks-monitoring.bicep --parameters project="$PROJECT" location="$AKS_LOCATION" locationShort="$AKS_LOCATION_SHORT"
az deployment group create --resource-group "$AKS_RG" --name aks --template-file iac/aks-alb-managed.bicep --parameters project="$PROJECT" location="$AKS_LOCATION" locationShort="$AKS_LOCATION_SHORT"
az deployment group create --resource-group "$AKS_RG" --name alb-managed-rbac --template-file iac/alb-managed-rbac.bicep --parameters project="$PROJECT" location="$AKS_LOCATION" locationShort="$AKS_LOCATION_SHORT"
az deployment group create --resource-group "$AKS_RG" --name aks-storage --template-file iac/aks-storage.bicep --parameters project="$PROJECT" location="$AKS_LOCATION" locationShort="$AKS_LOCATION_SHORT"
```

`alb-managed-rbac.bicep` is only needed for the Azure gateway (`azureAlbEnabled=true` in both
`network-infra.bicep` and `aks-alb-managed.bicep`). The default is Envoy Gateway, see below.

## Container logs

Sends what the containers in `simple-go` and `envoy-gateway-system` write to standard output and
standard error to a Log Analytics workspace, as the table `ContainerLogV2`. `aks-monitoring.bicep`
creates the workspace and a data collection rule. The AKS template, with `monitoringEnabled`
on by default, starts the `ama-logs` agent on every node and links it to the rule. The steps
under "Infrastructure" deploy both, in this order. On a cluster deployed without monitoring, run
both again; the node count and other settings stay as they are.

```bash
az deployment group create --resource-group "$AKS_RG" --name aks-monitoring --template-file iac/aks-monitoring.bicep --parameters project="$PROJECT" location="$AKS_LOCATION" locationShort="$AKS_LOCATION_SHORT"
az deployment group create --resource-group "$AKS_RG" --name aks --template-file iac/aks-alb-managed.bicep --parameters project="$PROJECT" location="$AKS_LOCATION" locationShort="$AKS_LOCATION_SHORT"
az aks command invoke -g "$AKS_RG" -n "$AKS_NAME" --command "kubectl get pod -n kube-system | grep ama-logs"
```

AKS installs the agent a few minutes after the deployment ends: one `ama-logs` pod per node and
one `ama-logs-rs`, all Running.

To deploy the cluster without log collection, pass `monitoringEnabled=false`. Change the collected
namespaces with `namespaces` in `aks-monitoring.bicep`.

- Cost: Log Analytics bills per GB received. Ingestion stops for the rest of the day after
  `dailyQuotaGb` (1 GB by default). Retention up to 31 days is included.
- The agent reaches Azure Monitor through the jump VM, like all outbound traffic. While the VM is
  stopped, no logs arrive, and lines that the node deletes in the meantime are lost.

`README.md` at the repository root has a test and queries.

## Attach the storage to AKS

| StorageClass | Access mode | Use for | Backed by |
|---|---|---|---|
| `azuredisk-db` | ReadWriteOnce | databases | Azure Disk, Premium SSD |
| `azurefile-nfs-shared` | ReadWriteMany | files shared between pods | Azure Files NFS, in the account from `aks-storage.bicep` |

The API server is private, so `az aks command invoke` runs kubectl inside the cluster.

```bash
out() { az deployment group show -g "$AKS_RG" -n aks-storage --query "properties.outputs.$1.value" -o tsv | tr -d '\r'; }

sed -e "s/__SKU__/$(out storageAccountSku)/" \
    -e "s/__STORAGE_RG__/$(out storageResourceGroup)/" \
    -e "s/__SHARED_ACCOUNT__/$(out storageAccountName)/" \
    iac/k8s/storage-classes.yaml > storage-classes.rendered.yaml

az aks command invoke -g "$AKS_RG" -n "$AKS_NAME" --command "kubectl apply -f storage-classes.rendered.yaml" --file storage-classes.rendered.yaml
```

The parameters of an existing StorageClass cannot be changed. To apply a change to them, run
`kubectl delete sc <name>` first. Existing volumes are not affected.

Optional test. It creates a billed 64 GiB disk and 100 GiB share. After a few minutes both
PVCs should be Bound, and the pod log should list both mounts.

```bash
az aks command invoke -g "$AKS_RG" -n "$AKS_NAME" --command "kubectl apply -f example-storage.yaml" --file iac/k8s/example-storage.yaml
az aks command invoke -g "$AKS_RG" -n "$AKS_NAME" --command "kubectl get pvc,pod; kubectl logs storage-test"
az aks command invoke -g "$AKS_RG" -n "$AKS_NAME" --command "kubectl delete -f example-storage.yaml" --file iac/k8s/example-storage.yaml
```

Both classes use `reclaimPolicy: Retain`: deleting a PVC leaves its disk or share, and the
cost, until you delete it yourself. That includes the test volumes. Disks are in the node
resource group (`MC_...`), so deleting the cluster deletes them too. Back up databases.

## Envoy ingress

Envoy Gateway serves HTTP (80) and HTTPS (443) on 10.237.2.4, the first usable address of
`subnet-ingress`. The jump VM forwards only 443 from its public IP, so outside traffic uses HTTPS.
With another `cidr`, change the address in `iac/k8s/envoy-gateway.yaml`. Run on the jump VM:

```bash
# Must print nothing. Otherwise see "Leftover Gateway API CRDs" below.
kubectl get crd -l app.kubernetes.io/managed-by=aks -o name | grep gateway.networking.k8s.io

helm install eg oci://docker.io/envoyproxy/gateway-helm --version v1.10.1 -n envoy-gateway-system --create-namespace
kubectl wait --timeout=5m -n envoy-gateway-system deployment/envoy-gateway --for=condition=Available

# Certificate for *.cilium.zoroto.net, used by the HTTPS listener. The .crt file needs the full chain.
kubectl create secret tls ingress-tls -n envoy-gateway-system --cert=<fullchain.crt> --key=<private.key>

kubectl apply -f iac/k8s/envoy-gateway.yaml
kubectl get gateway -n envoy-gateway-system   # ADDRESS 10.237.2.4, PROGRAMMED True
```

The jump VM forwards outside clients with their own public address as the source. Azure's
default security rules allow only VNet sources, so two rules let this traffic through:

- `Allow-Forward-HTTPS-Out` in `nsg-jump-akscsi`, from `network-infra.bicep`, lets the jump VM
  send it to 10.237.2.4.
- In the AKS node security group (`aks-agentpool-*-nsg` in the `MC_...` resource group), AKS
  adds a rule for 10.237.2.4, because the Envoy service sets `loadBalancerSourceRanges`.
  Narrow the ranges to limit who can connect.

Without either rule, only clients inside the VNet get an answer. Requests from the jump VM
itself still work, so test from outside.

The goapp chart attaches to this Gateway with an HTTPRoute for `goapp.cilium.zoroto.net`
(`httpRoute.hostnames` in `build/helm/values.yaml`). Other host names get a 404. Point its DNS
record at the jump VM's public IP. With the chart installed, test from outside the VNet,
before or after DNS is set up:

```bash
curl --resolve goapp.cilium.zoroto.net:443:<jump VM public IP> https://goapp.cilium.zoroto.net/
```

### Leftover Gateway API CRDs

On a cluster that once had `azureAlbEnabled=true`, AKS can leave its Gateway API CRDs behind.
`helm install` then fails with `conflicts with "eno-reconciler"`. First deploy
`network-infra.bicep` and `aks-alb-managed.bicep` with `azureAlbEnabled=false`, if not done yet.

Deleting a CRD also deletes every object of its type, so check what exists. Only GatewayClasses
should be listed; stop if there is anything you need:

```bash
kubectl get gatewayclass
kubectl get gateway,httproute,grpcroute,referencegrant -A
```

Then delete the CRDs:

```bash
kubectl delete crd {gatewayclasses,gateways,httproutes,grpcroutes,referencegrants}.gateway.networking.k8s.io
# After a minute, none of the five may be back. If they are, AKS still manages them.
kubectl get crd | grep gateway.networking.k8s.io
```

Now run the Envoy Gateway installation above.
