targetScope = 'resourceGroup'

param project string
param location string
param locationShort string

@description('Resource group where network-infra.bicep created the VNet/subnets.')
param infraResourceGroupName string = 'rg-${project}-${locationShort}-infra'

@description('Existing VNet name created by network-infra.bicep')
param vnetName string = 'vnet-${project}-${locationShort}'

@description('Existing AKS subnet name created by network-infra.bicep')
param subnetAksName string = 'subnet-aks'

@description('Existing delegated Application Gateway for Containers subnet name created by network-infra.bicep. Kept as an output so the Kubernetes ApplicationLoadBalancer YAML can reference it.')
param subnetIngressName string = 'subnet-ingress'

@description('AKS Kubernetes version. Keep this aligned with versions available in the target region.')
param kubernetesVersion string = '1.34'

@description('AKS node VM size.')
param nodeVmSize string = 'Standard_D4as_v5'

@description('Initial system node count.')
param systemNodeCount int = 3

@description('Minimum system node count when autoscaling.')
param systemNodeMinCount int = 3

@description('Maximum system node count when autoscaling.')
param systemNodeMaxCount int = 5

@description('Kubernetes service CIDR.')
param serviceCidr string = '10.240.0.0/16'

@description('Kubernetes DNS service IP. Must be inside serviceCidr.')
param dnsServiceIP string = '10.240.0.10'

@description('Installs the Azure ALB controller and the AKS-managed Gateway API CRDs. Keep false with Envoy Gateway, which installs its own, newer CRDs. Use the same value in network-infra.bicep.')
param azureAlbEnabled bool = false

@description('Sends container logs to Log Analytics (Container insights). Deploy aks-monitoring.bicep first: this uses its workspace and data collection rule. Set false to deploy without them.')
param monitoringEnabled bool = true

// Created by aks-monitoring.bicep.
var workspaceId = resourceId('Microsoft.OperationalInsights/workspaces', 'log-${project}-${locationShort}')
var dataCollectionRuleId = resourceId('Microsoft.Insights/dataCollectionRules', 'dcr-ci-${project}-${locationShort}')

module networkRefs './infraRefs.bicep' = {
  name: 'infraRefs'
  scope: resourceGroup(infraResourceGroupName)
  params: {
    vnetName: vnetName
    subnetAksName: subnetAksName
    subnetIngressName: subnetIngressName
  }
}

resource uaiAks 'Microsoft.ManagedIdentity/userAssignedIdentities@2023-01-31' = {
  name: 'uai-aks-${project}-${locationShort}'
  location: location
}

// This module runs in the infra resource group, where the VNet exists.
// It assigns the AKS UAI Network Contributor on the VNet without directly
// cross-scoping the extension resource from this AKS deployment file.
module aksNetworkRole './infraAksNetworkRole.bicep' = {
  name: 'aksNetworkRole'
  scope: resourceGroup(infraResourceGroupName)
  params: {
    vnetName: vnetName
    aksPrincipalId: uaiAks.properties.principalId
  }
}

resource aks 'Microsoft.ContainerService/managedClusters@2025-09-02-preview' = {
  name: 'aks-${project}-${locationShort}'
  location: location
  identity: {
    type: 'UserAssigned'
    userAssignedIdentities: {
      '${uaiAks.id}': {}
    }
  }
  properties: {
    dnsPrefix: 'aks-${project}'
    kubernetesVersion: kubernetesVersion

    oidcIssuerProfile: {
      enabled: true
    }

    securityProfile: {
      workloadIdentity: {
        enabled: true
      }
    }

    agentPoolProfiles: [
      {
        name: 'system'
        count: systemNodeCount
        minCount: systemNodeMinCount
        maxCount: systemNodeMaxCount
        enableAutoScaling: true
        vmSize: nodeVmSize
        mode: 'System'
        vnetSubnetID: networkRefs.outputs.subnetAksId
      }
    ]

    // Disk CSI serves ReadWriteOnce volumes, file CSI serves ReadWriteMany.
    storageProfile: {
      diskCSIDriver: {
        enabled: true
      }
      fileCSIDriver: {
        enabled: true
      }
      snapshotController: {
        enabled: true
      }
    }

    networkProfile: {
      networkPlugin: 'azure'
      networkPluginMode: 'overlay'
      networkDataplane: 'cilium'
      outboundType: 'userDefinedRouting'
      serviceCidr: serviceCidr
      dnsServiceIP: dnsServiceIP
    }

    // ALB-managed Application Gateway for Containers.
    // The AKS ALB Controller creates the Azure ServiceNetworking resources
    // after you apply an ApplicationLoadBalancer Kubernetes resource.
    ingressProfile: {
      applicationLoadBalancer: {
        enabled: azureAlbEnabled
      }
      gatewayAPI: {
        installation: azureAlbEnabled ? 'Standard' : 'Disabled'
      }
    }

    apiServerAccessProfile: {
      enablePrivateCluster: true
    }

    // The monitoring agent signs in with its managed identity, not a workspace key.
    addonProfiles: monitoringEnabled ? {
      omsagent: {
        enabled: true
        config: {
          logAnalyticsWorkspaceResourceID: workspaceId
          useAADAuth: 'true'
        }
      }
    } : {}
  }
  dependsOn: [
    aksNetworkRole
  ]
}

// Tells the monitoring agent what to collect and where to send it.
resource containerInsightsRule 'Microsoft.Insights/dataCollectionRuleAssociations@2023-03-11' = if (monitoringEnabled) {
  name: 'ContainerInsightsExtension'
  scope: aks
  properties: {
    dataCollectionRuleId: dataCollectionRuleId
    description: 'Container logs, pods and events to Log Analytics'
  }
}

output aksName string = aks.name
output nodeResourceGroup string = aks.properties.nodeResourceGroup
output aksIdentityPrincipalId string = uaiAks.properties.principalId
output vnetId string = networkRefs.outputs.vnetId
output subnetAksId string = networkRefs.outputs.subnetAksId
output subnetIngressId string = networkRefs.outputs.subnetIngressId
