targetScope = 'resourceGroup'

// Premium Azure Files (NFS 4.1) account for volumes shared by several pods
// (ReadWriteMany), used by the AKS Azure Files CSI driver.
// Database volumes (ReadWriteOnce) use Azure Disk instead. The disk CSI driver
// creates those on demand, so they need no storage account and nothing here.
// Deploy after aks-alb-managed.bicep, into the same resource group. Then apply
// k8s/storage-classes.yaml, which makes the cluster use this account.

param project string
param location string
param locationShort string

@description('Resource group where network-infra.bicep created the VNet.')
param infraResourceGroupName string = 'rg-${project}-${locationShort}-infra'

param vnetName string = 'vnet-${project}-${locationShort}'
param subnetPeName string = 'subnet-pe'

@description('AKS cluster identity created by aks-alb-managed.bicep. The CSI driver uses it to create the file shares.')
param aksIdentityName string = 'uai-aks-${project}-${locationShort}'

@description('NFS shares need a premium SKU. Premium_ZRS also survives the loss of a zone.')
@allowed([
  'Premium_LRS'
  'Premium_ZRS'
])
param skuName string = 'Premium_LRS'

// Must be globally unique, lowercase alphanumeric, at most 24 characters.
var accountName = '${toLower(take(replace('st${project}${locationShort}', '-', ''), 16))}${take(uniqueString(resourceGroup().id), 8)}'

var storageAccountContributorRoleId = subscriptionResourceId('Microsoft.Authorization/roleDefinitions', '17d1049b-9a84-46fb-8f53-869881c3d3ab')

resource vnet 'Microsoft.Network/virtualNetworks@2023-11-01' existing = {
  scope: resourceGroup(infraResourceGroupName)
  name: vnetName

  resource subnetPe 'subnets' existing = {
    name: subnetPeName
  }
}

resource aksIdentity 'Microsoft.ManagedIdentity/userAssignedIdentities@2023-01-31' existing = {
  name: aksIdentityName
}

resource account 'Microsoft.Storage/storageAccounts@2023-05-01' = {
  name: accountName
  location: location
  kind: 'FileStorage'
  sku: {
    name: skuName
  }
  properties: {
    minimumTlsVersion: 'TLS1_2'
    // Azure Files rejects plain NFS mounts while this is true. The traffic stays
    // inside the VNet, because the private endpoint is the only way in.
    supportsHttpsTrafficOnly: false
    allowBlobPublicAccess: false
    // NFS mounts are authorized by network, not by account key.
    allowSharedKeyAccess: false
    publicNetworkAccess: 'Disabled'
    networkAcls: {
      defaultAction: 'Deny'
      bypass: 'None'
    }
  }
}

// Lets the CSI driver create, resize and delete shares in this account only.
resource accountRole 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  name: guid(account.id, aksIdentity.id, storageAccountContributorRoleId)
  scope: account
  properties: {
    roleDefinitionId: storageAccountContributorRoleId
    principalId: aksIdentity.properties.principalId
    principalType: 'ServicePrincipal'
  }
}

resource dnsZone 'Microsoft.Network/privateDnsZones@2020-06-01' = {
  name: 'privatelink.file.${environment().suffixes.storage}'
  location: 'global'
}

resource dnsZoneLink 'Microsoft.Network/privateDnsZones/virtualNetworkLinks@2020-06-01' = {
  parent: dnsZone
  name: 'link-${vnetName}'
  location: 'global'
  properties: {
    registrationEnabled: false
    virtualNetwork: {
      id: vnet.id
    }
  }
}

resource privateEndpoint 'Microsoft.Network/privateEndpoints@2023-11-01' = {
  name: 'pe-${accountName}'
  location: location
  properties: {
    subnet: {
      id: vnet::subnetPe.id
    }
    privateLinkServiceConnections: [
      {
        name: 'file'
        properties: {
          privateLinkServiceId: account.id
          groupIds: [
            'file'
          ]
        }
      }
    ]
  }
}

resource dnsZoneGroup 'Microsoft.Network/privateEndpoints/privateDnsZoneGroups@2023-11-01' = {
  parent: privateEndpoint
  name: 'default'
  properties: {
    privateDnsZoneConfigs: [
      {
        name: 'file'
        properties: {
          privateDnsZoneId: dnsZone.id
        }
      }
    ]
  }
}

output storageResourceGroup string = resourceGroup().name
output storageAccountName string = account.name
output storageAccountSku string = skuName
