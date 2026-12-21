targetScope = 'resourceGroup'

param project string
param location string
param locationShort string
param cidr string

param adminUsername string = 'ansible'
@secure()
param adminPassword string

@description('Private IP assigned to the jump VM inside-facing NIC. Example: 10.207.0.60')
param jumpVmInternalIp string

@description('Private IP that the jump VM forwards inbound public 443 traffic to. Empty means the fourth usable address of subnet-ingress (x.x.2.4).')
param inboundForwardIp string = ''

@description('Delegates subnet-ingress to Application Gateway for Containers. Keep false with Envoy Gateway: a delegated subnet cannot hold its load balancer. Use the same value in aks-alb-managed.bicep.')
param azureAlbEnabled bool = false

// Regions that offer Microsoft.DevTestLab/schedules. Elsewhere (e.g. italynorth) the jump VM gets no auto-shutdown.
var autoShutdownRegions = [
  'australiacentral'
  'australiacentral2'
  'australiaeast'
  'australiasoutheast'
  'brazilsouth'
  'brazilsoutheast'
  'canadacentral'
  'canadaeast'
  'centralindia'
  'centralus'
  'eastasia'
  'eastus'
  'eastus2'
  'francecentral'
  'francesouth'
  'germanywestcentral'
  'japaneast'
  'japanwest'
  'jioindiawest'
  'koreacentral'
  'koreasouth'
  'northcentralus'
  'northeurope'
  'norwayeast'
  'qatarcentral'
  'southafricanorth'
  'southcentralus'
  'southeastasia'
  'southindia'
  'swedencentral'
  'switzerlandnorth'
  'switzerlandwest'
  'uaenorth'
  'uksouth'
  'ukwest'
  'westcentralus'
  'westeurope'
  'westindia'
  'westus'
  'westus2'
  'westus3'
]
var autoShutdownSupported = contains(autoShutdownRegions, toLower(replace(location, ' ', '')))

var vnetName = 'vnet-${project}-${locationShort}'
var subnetJumpOutName = 'subnet-jumpout'
var subnetJumpInName = 'subnet-jumpin'
var subnetPeName = 'subnet-pe'
var subnetAksName = 'subnet-aks'
var subnetEgressName = 'subnet-egress'
var subnetIngressName = 'subnet-ingress'

// Layout for cidr=10.207.0.0/20:
// subnet-jumpout : 10.207.0.0/27
// subnet-jumpin  : 10.207.0.32/27
// subnet-pe      : 10.207.0.64/27
// subnet-aks     : 10.207.0.128/25
// subnet-egress  : 10.207.1.0/25
// subnet-ingress : 10.207.2.0/24  (required size for Application Gateway for Containers association)
var jumpOutCidr = cidrSubnet(cidr, 27, 0)
var jumpInCidr = cidrSubnet(cidr, 27, 1)
var peCidr = cidrSubnet(cidr, 27, 2)
var aksCidr = cidrSubnet(cidr, 25, 1)
var egressCidr = cidrSubnet(cidr, 25, 2)
var ingressCidr = cidrSubnet(cidr, 24, 2)

// Placeholders are used because ''' strings do not support interpolation.
var jumpCloudInitTemplate = '''
#cloud-config
packages:
  - iptables-services

runcmd:
  - sysctl -w net.ipv4.ip_forward=1
  - sysctl -w net.ipv4.conf.all.rp_filter=0
  - sysctl -w net.ipv4.conf.default.rp_filter=0
  - sysctl -w net.ipv4.conf.eth0.rp_filter=0
  - sysctl -w net.ipv4.conf.eth1.rp_filter=0

  - echo "net.ipv4.ip_forward=1" >> /etc/sysctl.conf
  - echo "net.ipv4.conf.all.rp_filter=0" >> /etc/sysctl.conf
  - echo "net.ipv4.conf.default.rp_filter=0" >> /etc/sysctl.conf
  - echo "net.ipv4.conf.eth0.rp_filter=0" >> /etc/sysctl.conf
  - echo "net.ipv4.conf.eth1.rp_filter=0" >> /etc/sysctl.conf

  - iptables -A FORWARD -i eth1 -o eth0 -j ACCEPT
  - iptables -A FORWARD -i eth0 -o eth1 -m state --state RELATED,ESTABLISHED -j ACCEPT
  - iptables -t nat -A POSTROUTING -o eth0 -j MASQUERADE

  - iptables -t nat -A PREROUTING -i eth0 -p tcp --dport 443 -j DNAT --to-destination __FORWARD_IP__:443
  - iptables -A FORWARD -p tcp -d __FORWARD_IP__ --dport 443 -m state --state NEW,ESTABLISHED,RELATED -j ACCEPT
  - iptables -A FORWARD -p tcp -s __FORWARD_IP__ --sport 443 -m state --state ESTABLISHED,RELATED -j ACCEPT
 
  - iptables -P FORWARD DROP

  - service iptables save || iptables-save > /etc/sysconfig/iptables
  - systemctl enable iptables
  # Return traffic must leave through eth1: now (ip route) and after a reboot (nmcli).
  - ip route replace __AKS_CIDR__ via __JUMPIN_GATEWAY__ dev eth1
  - ip route replace __INGRESS_CIDR__ via __JUMPIN_GATEWAY__ dev eth1
  - nmcli connection modify "System eth1" +ipv4.routes "__AKS_CIDR__ __JUMPIN_GATEWAY__"
  - nmcli connection modify "System eth1" +ipv4.routes "__INGRESS_CIDR__ __JUMPIN_GATEWAY__"
'''
var forwardIp = empty(inboundForwardIp) ? cidrHost(ingressCidr, 3) : inboundForwardIp
var jumpCloudInit = replace(replace(replace(replace(jumpCloudInitTemplate, '__FORWARD_IP__', forwardIp), '__AKS_CIDR__', aksCidr), '__INGRESS_CIDR__', ingressCidr), '__JUMPIN_GATEWAY__', cidrHost(jumpInCidr, 0))

resource routeTableAks 'Microsoft.Network/routeTables@2023-11-01' = {
  name: 'rt-aks-${project}'
  location: location
  properties: {
    routes: [
      {
        name: 'default-route'
        properties: {
          addressPrefix: '0.0.0.0/0'
          nextHopType: 'VirtualAppliance'
          nextHopIpAddress: jumpVmInternalIp
        }
      }
    ]
  }
}

resource routeTableIngress 'Microsoft.Network/routeTables@2023-11-01' = {
  name: 'rt-ingress-${project}'
  location: location
  properties: {
    routes: [
      {
        name: 'default-route-via-jump'
        properties: {
          addressPrefix: '0.0.0.0/0'
          nextHopType: 'VirtualAppliance'
          nextHopIpAddress: jumpVmInternalIp
        }
      }
    ]
  }
}

resource vnet 'Microsoft.Network/virtualNetworks@2023-11-01' = {
  name: vnetName
  location: location
  properties: {
    addressSpace: {
      addressPrefixes: [
        cidr
      ]
    }
  }
}

resource subnetJumpOut 'Microsoft.Network/virtualNetworks/subnets@2023-11-01' = {
  parent: vnet
  name: subnetJumpOutName
  properties: {
    addressPrefix: jumpOutCidr
  }
}

resource subnetJumpIn 'Microsoft.Network/virtualNetworks/subnets@2023-11-01' = {
  parent: vnet
  name: subnetJumpInName
  dependsOn: [
	subnetJumpOut
  ]
  properties: {
    addressPrefix: jumpInCidr
  }
}

resource subnetPe 'Microsoft.Network/virtualNetworks/subnets@2023-11-01' = {
  parent: vnet
  name: subnetPeName
  dependsOn: [
	subnetJumpIn
  ]
  properties: {
    addressPrefix: peCidr
    privateEndpointNetworkPolicies: 'Disabled'
  }
}

resource subnetAks 'Microsoft.Network/virtualNetworks/subnets@2023-11-01' = {
  parent: vnet
  name: subnetAksName
  dependsOn: [
	subnetPe
  ]
  properties: {
    addressPrefix: aksCidr
    routeTable: {
      id: routeTableAks.id
    }
  }
}

resource subnetEgress 'Microsoft.Network/virtualNetworks/subnets@2023-11-01' = {
  parent: vnet
  name: subnetEgressName
  dependsOn: [
	subnetAks
  ]
  properties: {
    addressPrefix: egressCidr
  }
}

resource subnetIngress 'Microsoft.Network/virtualNetworks/subnets@2023-11-01' = {
  parent: vnet
  name: subnetIngressName
  dependsOn: [
	subnetEgress
  ]
  properties: {
    addressPrefix: ingressCidr
    routeTable: {
      id: routeTableIngress.id
    }
    delegations: azureAlbEnabled ? [
      {
        name: 'alb-delegation'
        properties: {
          serviceName: 'Microsoft.ServiceNetworking/trafficControllers'
        }
      }
    ] : []
  }
}

resource publicIp 'Microsoft.Network/publicIPAddresses@2023-11-01' = {
  name: 'pip-jump-${project}-${locationShort}'
  location: location
  sku: {
    name: 'Standard'
  }
  properties: {
    publicIPAllocationMethod: 'Static'
  }
}

resource nsgJump 'Microsoft.Network/networkSecurityGroups@2023-11-01' = {
  name: 'nsg-jump-${project}'
  location: location
  properties: {
    securityRules: [
      {
        name: 'Allow-VNet-Inbound'
        properties: {
          priority: 900
          direction: 'Inbound'
          access: 'Allow'
          protocol: '*'
          sourcePortRange: '*'
          destinationPortRange: '*'
          sourceAddressPrefix: 'VirtualNetwork'
          destinationAddressPrefix: 'VirtualNetwork'
        }
      }
      {
        name: 'Allow-SSH'
        properties: {
          priority: 1000
          direction: 'Inbound'
          access: 'Allow'
          protocol: 'Tcp'
          sourcePortRange: '*'
          destinationPortRange: '22'
          sourceAddressPrefix: '*'
          destinationAddressPrefix: '*'
        }
      }
      {
        name: 'Allow-HTTPS-443'
        properties: {
          priority: 1001
          direction: 'Inbound'
          access: 'Allow'
          protocol: 'Tcp'
          sourcePortRange: '*'
          destinationPortRange: '443'
          sourceAddressPrefix: '*'
          destinationAddressPrefix: '*'
        }
      }
      {
        name: 'Allow-HTTP-80'
        properties: {
          priority: 1002
          direction: 'Inbound'
          access: 'Allow'
          protocol: 'Tcp'
          sourcePortRange: '*'
          destinationPortRange: '80'
          sourceAddressPrefix: '*'
          destinationAddressPrefix: '*'
        }
      }
      // Forwarded HTTPS keeps the client's public address as its source, which the
      // default AllowVnetOutBound rule does not match, so it needs its own rule.
      {
        name: 'Allow-Forward-HTTPS-Out'
        properties: {
          priority: 1000
          direction: 'Outbound'
          access: 'Allow'
          protocol: 'Tcp'
          sourcePortRange: '*'
          destinationPortRange: '443'
          sourceAddressPrefix: '*'
          destinationAddressPrefix: forwardIp
        }
      }
    ]
  }
}

resource nicPrimary 'Microsoft.Network/networkInterfaces@2023-11-01' = {
  name: 'nic-jump-primary-${project}'

  dependsOn: [
	subnetIngress
  ]
  
  location: location
  properties: {
    enableIPForwarding: true
    networkSecurityGroup: {
      id: nsgJump.id
    }
    ipConfigurations: [
      {
        name: 'ipconfig1'
        properties: {
          subnet: {
            id: subnetJumpOut.id
          }
          privateIPAllocationMethod: 'Dynamic'
          publicIPAddress: {
            id: publicIp.id
          }
        }
      }
    ]
  }
}

resource nicSecondary 'Microsoft.Network/networkInterfaces@2023-11-01' = {
  name: 'nic-jump-secondary-${project}'

  dependsOn: [
	nicPrimary
  ]
  
  location: location
  properties: {
    enableIPForwarding: true
    networkSecurityGroup: {
      id: nsgJump.id
    }
    ipConfigurations: [
      {
        name: 'ipconfig1'
        properties: {
          subnet: {
            id: subnetJumpIn.id
          }
          privateIPAllocationMethod: 'Static'
          privateIPAddress: jumpVmInternalIp
        }
      }
    ]
  }
}

resource vm 'Microsoft.Compute/virtualMachines@2023-09-01' = {
  name: 'vm-jump-${project}-${locationShort}'
  location: location
  plan: {
    publisher: 'resf'
    product: 'rockylinux-x86_64'
    name: '9-base'
  }
  properties: {
    hardwareProfile: {
      vmSize: 'Standard_B4s_v2'
    }
    osProfile: {
      computerName: 'jumpvm'
      adminUsername: adminUsername
      adminPassword: adminPassword
      linuxConfiguration: {
        disablePasswordAuthentication: false
      }
      customData: base64(jumpCloudInit)

    }
    storageProfile: {
      imageReference: {
        publisher: 'resf'
        offer: 'rockylinux-x86_64'
        sku: '9-base'
        version: 'latest'
      }
      osDisk: {
        createOption: 'FromImage'
        diskSizeGB: 50
        managedDisk: {
          storageAccountType: 'Premium_LRS'
        }
      }
    }
    networkProfile: {
      networkInterfaces: [
        {
          id: nicPrimary.id
          properties: {
            primary: true
          }
        }
        {
          id: nicSecondary.id
          properties: {
            primary: false
          }
        }
      ]
    }
  }
}

resource autoShutdown 'Microsoft.DevTestLab/schedules@2018-09-15' = if (autoShutdownSupported) {
  name: 'shutdown-computevm-${vm.name}'
  location: location
  properties: {
    status: 'Enabled'
    taskType: 'ComputeVmShutdownTask'
    dailyRecurrence: {
      time: '1830'
    }
    timeZoneId: 'UTC'
    targetResourceId: vm.id
    notificationSettings: {
      status: 'Disabled'
      timeInMinutes: 30
    }
  }
}

output vnetName string = vnet.name
output vnetId string = vnet.id
output subnetAksId string = subnetAks.id
output subnetIngressId string = subnetIngress.id
output jumpPublicIpId string = publicIp.id
output jumpPublicIpAddress string = publicIp.properties.ipAddress
output jumpPrivateIp string = jumpVmInternalIp
