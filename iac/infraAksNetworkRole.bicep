targetScope = 'resourceGroup'

param vnetName string
param aksPrincipalId string

resource vnet 'Microsoft.Network/virtualNetworks@2023-11-01' existing = {
  name: vnetName
}

resource roleAssignAksVNet 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  name: guid(vnet.id, aksPrincipalId, 'network-contributor-vnet-wide')
  scope: vnet
  properties: {
    roleDefinitionId: subscriptionResourceId('Microsoft.Authorization/roleDefinitions', '4d97b98b-1d4f-4787-a291-c67834d212e7') // Network Contributor
    principalId: aksPrincipalId
    principalType: 'ServicePrincipal'
  }
}

output vnetId string = vnet.id
output aksNetworkRoleAssignmentId string = roleAssignAksVNet.id
