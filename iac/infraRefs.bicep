targetScope = 'resourceGroup'

param vnetName string
param subnetAksName string
param subnetIngressName string

@description('Optional principal ID to grant Network Contributor on subnet-ingress. Leave empty for reference-only usage.')
param subnetIngressNetworkContributorPrincipalId string = ''

@allowed([
  'ServicePrincipal'
  'User'
  'Group'
  'ForeignGroup'
  'Device'
])
param subnetIngressNetworkContributorPrincipalType string = 'ServicePrincipal'

@description('Stable seed for role assignment name. Pass a start-time-safe value such as the managed identity resource ID.')
param subnetIngressNetworkContributorNameSeed string = ''

var networkContributorRoleId = subscriptionResourceId(
  'Microsoft.Authorization/roleDefinitions',
  '4d97b98b-1d4f-4787-a291-c67834d212e7'
)

var subnetIngressNetworkContributorEffectiveNameSeed = empty(subnetIngressNetworkContributorNameSeed)
  ? subnetIngressNetworkContributorPrincipalId
  : subnetIngressNetworkContributorNameSeed

resource vnet 'Microsoft.Network/virtualNetworks@2023-11-01' existing = {
  name: vnetName
}

resource subnetAks 'Microsoft.Network/virtualNetworks/subnets@2023-11-01' existing = {
  parent: vnet
  name: subnetAksName
}

resource subnetIngress 'Microsoft.Network/virtualNetworks/subnets@2023-11-01' existing = {
  parent: vnet
  name: subnetIngressName
}

// Needed for Microsoft.Network/virtualNetworks/subnets/join/action on the delegated subnet.
resource subnetIngressNetworkContributor 'Microsoft.Authorization/roleAssignments@2022-04-01' = if (!empty(subnetIngressNetworkContributorPrincipalId)) {
  name: guid(
    subnetIngress.id,
    subnetIngressNetworkContributorEffectiveNameSeed,
    'network-contributor-subnet-join'
  )
  scope: subnetIngress
  properties: {
    roleDefinitionId: networkContributorRoleId
    principalId: subnetIngressNetworkContributorPrincipalId
    principalType: subnetIngressNetworkContributorPrincipalType
  }
}

output vnetId string = vnet.id
output subnetAksId string = subnetAks.id
output subnetIngressId string = subnetIngress.id
