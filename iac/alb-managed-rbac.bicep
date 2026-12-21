targetScope = 'resourceGroup'

param project string
param location string
param locationShort string

@description('Resource group where network-infra.bicep created the VNet/subnets.')
param infraResourceGroupName string = 'rg-${project}-${locationShort}-infra'

@description('Existing VNet name created by network-infra.bicep')
param vnetName string = 'vnet-${project}-${locationShort}'

@description('Existing AKS subnet name created by network-infra.bicep. Required by infraRefs.bicep output, even though this RBAC file only uses subnet-ingress.')
param subnetAksName string = 'subnet-aks'

@description('Existing delegated Application Gateway for Containers subnet name created by network-infra.bicep')
param subnetIngressName string = 'subnet-ingress'

@description('AKS cluster name. Defaults to the name used by aks-alb-managed.bicep')
param aksName string = 'aks-${project}-${locationShort}'

@description('AKS node resource group. Defaults to AKS managed node RG naming convention.')
param nodeResourceGroupName string = 'mc_rg-${project}-${locationShort}_${aksName}_${location}'

@description('Managed identity created by the AKS Application Load Balancer add-on.')
param albIdentityName string = 'applicationloadbalancer-${aksName}'

resource albIdentity 'Microsoft.ManagedIdentity/userAssignedIdentities@2023-01-31' existing = {
  scope: resourceGroup(nodeResourceGroupName)
  name: albIdentityName
}

// Reuse infraRefs.bicep in the infra resource group.
// The module owns the subnet resource reference and creates the subnet-scoped
// Network Contributor role assignment for the ALB controller identity.
module networkRefs './infraRefs.bicep' = {
  name: 'infraRefs-alb-rbac'
  scope: resourceGroup(infraResourceGroupName)
  params: {
    vnetName: vnetName
    subnetAksName: subnetAksName
    subnetIngressName: subnetIngressName
    subnetIngressNetworkContributorPrincipalId: albIdentity.properties.principalId
    subnetIngressNetworkContributorPrincipalType: 'ServicePrincipal'
    subnetIngressNetworkContributorNameSeed: albIdentity.id
  }
}

output albIdentityPrincipalId string = albIdentity.properties.principalId
output subnetIngressId string = networkRefs.outputs.subnetIngressId
