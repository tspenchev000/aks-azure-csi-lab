# Rebuild from scratch

Deletes the whole `akscsi` environment and deploys it again, in order. `README.md` explains
each part. The one-time subscription setup in `README.md` is already done and stays done.

Run the Azure steps in Bash (Git Bash on Windows) from the repository root, signed in with
`az login`. Run the Kubernetes steps on the jump VM, because the AKS API server is private.

## 0. Before deleting

Everything in the two resource groups is lost, including the goapp disks, the NFS share, the
request log and the stress files. Keep elsewhere what you need:

- the certificate for `*.cilium.zoroto.net` (`fullchain.pem`, `privkey.pem`)
- anything else in the jump VM's home directory

The jump VM's public IP changes, so DNS needs updating afterwards (step 4).

The Log Analytics workspace is not deleted at once: Azure keeps a deleted workspace for 14 days.
Step 3 creates one with the same name in the same group and region, which brings the old one
back, with the logs it still holds, so old stress runs can show up in the queries.

```bash
SUBSCRIPTION_ID="<your subscription id>"
az account set --subscription "$SUBSCRIPTION_ID"

AKS_LOCATION=italynorth
AKS_LOCATION_SHORT=itno
PROJECT=akscsi
SSH_SOURCE="<your public IP>"   # the only address that may SSH to the jump VM, for example from: curl -s https://api.ipify.org
INFRA_RG="rg-$PROJECT-$AKS_LOCATION_SHORT-infra"
AKS_RG="rg-$PROJECT-$AKS_LOCATION_SHORT"
AKS_NAME="aks-$PROJECT-$AKS_LOCATION_SHORT"
```

## 1. Delete

Delete the AKS group first and wait for it: the cluster and the storage private endpoint use
the VNet, which blocks deleting the infra group until they are gone. Deleting the cluster also
deletes its node resource group (`MC_...`). Other resource groups in the subscription are not
touched.

```bash
az group list --query "[?contains(name, '$PROJECT')].name" -o tsv   # what will go
az group delete --name "$AKS_RG" --yes          # 10-20 minutes
az group delete --name "$INFRA_RG" --yes
az group list --query "[?contains(name, '$PROJECT')].name" -o tsv   # must print nothing
```

## 2. Network and jump VM

Prompts for `adminPassword`, the password of the jump VM user `ansible`.

```bash
az group create --name "$INFRA_RG" --location "$AKS_LOCATION"
az deployment group create --resource-group "$INFRA_RG" --template-file iac/network-infra.bicep --parameters project="$PROJECT" location="$AKS_LOCATION" locationShort="$AKS_LOCATION_SHORT" cidr="10.237.0.0/20" jumpVmInternalIp="10.237.0.60" sshSourceAddressPrefix="$SSH_SOURCE"

JUMP_IP=$(az network public-ip show -g "$INFRA_RG" -n "pip-jump-$PROJECT-$AKS_LOCATION_SHORT" --query ipAddress -o tsv | tr -d '\r')
echo "$JUMP_IP"
```

## 3. AKS and storage

`alb-managed-rbac.bicep` is not needed: it is only for the Azure gateway, which is off.
`aks-monitoring.bicep` must come before the cluster, which sends its container logs there.

```bash
az group create --name "$AKS_RG" --location "$AKS_LOCATION"
az deployment group create --resource-group "$AKS_RG" --name aks-monitoring --template-file iac/aks-monitoring.bicep --parameters project="$PROJECT" location="$AKS_LOCATION" locationShort="$AKS_LOCATION_SHORT"
az deployment group create --resource-group "$AKS_RG" --name aks --template-file iac/aks-alb-managed.bicep --parameters project="$PROJECT" location="$AKS_LOCATION" locationShort="$AKS_LOCATION_SHORT"
az deployment group create --resource-group "$AKS_RG" --name aks-storage --template-file iac/aks-storage.bicep --parameters project="$PROJECT" location="$AKS_LOCATION" locationShort="$AKS_LOCATION_SHORT"
```

## 4. DNS

Point `goapp.cilium.zoroto.net` at the new `$JUMP_IP`. The test in step 9 works before that.

## 5. Jump VM tools

Keep the certificate files in `nogit/` at the repository root, which
`.gitignore` keeps out of git. Copy them to the jump VM, then sign in:

```bash
scp nogit/fullchain.pem nogit/privkey.pem ansible@"$JUMP_IP":~
ssh ansible@"$JUMP_IP"
```

On the jump VM (Rocky Linux 9), install git, the Azure CLI, kubectl and Helm:

```bash
sudo dnf install -y git
sudo rpm --import https://packages.microsoft.com/keys/microsoft.asc
sudo dnf install -y https://packages.microsoft.com/config/rhel/9.0/packages-microsoft-prod.rpm
sudo dnf install -y azure-cli
sudo az aks install-cli
curl -fsSL https://raw.githubusercontent.com/helm/helm/main/scripts/get-helm-3 | bash

sudo dnf install -y bash-completion
echo "source <(kubectl completion bash)" >> ~/.bashrc
echo "alias k=kubectl" >> ~/.bashrc
echo "complete -F __start_kubectl k" >> ~/.bashrc

sudo mkdir -p /opt/csi && sudo chown "$USER" /opt/csi && cd /opt/csi
git clone https://github.com/tspenchev000/aks-azure-csi-lab.git
cd aks-azure-csi-lab

az login
az account set --subscription "<your subscription id>"
az aks get-credentials -g rg-akscsi-itno -n aks-akscsi-itno
kubectl get nodes   # 3 nodes, Ready
```

## 6. Storage classes

On the jump VM, from `/opt/csi/aks-azure-csi-lab`:

```bash
out() { az deployment group show -g rg-akscsi-itno -n aks-storage --query "properties.outputs.$1.value" -o tsv; }
sed -e "s/__SKU__/$(out storageAccountSku)/" \
    -e "s/__STORAGE_RG__/$(out storageResourceGroup)/" \
    -e "s/__SHARED_ACCOUNT__/$(out storageAccountName)/" \
    iac/k8s/storage-classes.yaml | kubectl apply -f -
kubectl get storageclass azuredisk-db azurefile-nfs-shared
```

## 7. Envoy Gateway

On a new cluster AKS installs no Gateway API CRDs, so the first command prints nothing and the
CRD cleanup in `README.md` is not needed.

```bash
kubectl get crd -l app.kubernetes.io/managed-by=aks -o name | grep gateway.networking.k8s.io

helm install eg oci://docker.io/envoyproxy/gateway-helm --version v1.10.1 -n envoy-gateway-system --create-namespace
kubectl wait --timeout=5m -n envoy-gateway-system deployment/envoy-gateway --for=condition=Available

kubectl create secret tls ingress-tls -n envoy-gateway-system --cert="$HOME/fullchain.pem" --key="$HOME/privkey.pem"
kubectl apply -f iac/k8s/envoy-gateway.yaml
kubectl get gateway,svc -n envoy-gateway-system
```

Wait until the Gateway shows address `10.237.2.4` and `PROGRAMMED True`, and the service lists
ports 80 and 443. If 443 is missing, `kubectl describe gateway ingress -n envoy-gateway-system`
shows why, for example an expired certificate.

## 8. goapp

```bash
helm install simple-app build/helm -n simple-go --create-namespace
kubectl get pod,pvc,httproute -n simple-go
```

After a few minutes the two goapp pods (`simple-go-depl-0` and `-1`) and the `log-shell` pod
are Running, and the three PVCs (one disk per goapp pod and the shared NFS volume) are Bound.

## 9. Test

From the jump VM, through Envoy:

```bash
curl --resolve goapp.cilium.zoroto.net:443:10.237.2.4 https://goapp.cilium.zoroto.net/
```

From outside, for example your PC. This is the real test: requests from the jump VM work even
when the security rules for outside traffic are missing (see "Envoy ingress" in `README.md`).

```bash
curl --resolve goapp.cilium.zoroto.net:443:<JUMP_IP> https://goapp.cilium.zoroto.net/   # before DNS
curl https://goapp.cilium.zoroto.net/                                                   # after DNS
```

Both return the goapp home page. Then delete the certificate files from the jump VM's home
directory, if you keep a copy elsewhere.

## 10. Container logs

AKS installs the log agent a few minutes after the AKS deployment ends. On the jump VM:

```bash
kubectl get pod -n kube-system | grep ama-logs   # one ama-logs per node and one ama-logs-rs, Running
```

Then run the test under "Logs in Azure Monitor" in the root `README.md`: `/stress-stdout` on
both pods, and the query "Did every stress line arrive?". The first lines appear in the
workspace a few minutes after the agent starts; later lines in about 10 seconds.
