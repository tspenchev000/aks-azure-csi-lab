targetScope = 'resourceGroup'

// Log Analytics workspace and data collection rule for Container insights.
// The AKS monitoring agent (ama-logs) reads what containers write to standard
// output and standard error and sends it to the workspace, as ContainerLogV2.
// Deploy before aks-alb-managed.bicep, into the same resource group: that
// template turns on the agent and links it to this rule (monitoringEnabled).

param project string
param location string
param locationShort string

@description('Namespaces whose logs, pods and events are collected. Others are ignored, which keeps the cost down.')
param namespaces array = [
  'simple-go'
  'envoy-gateway-system'
]

@description('Days to keep the logs. Up to 31 days cost nothing extra.')
@minValue(30)
@maxValue(730)
param retentionInDays int = 30

@description('Ingestion stops for the rest of the day after this many GB, so that a large stress run cannot cost much. -1 means no limit.')
param dailyQuotaGb int = 1

resource workspace 'Microsoft.OperationalInsights/workspaces@2023-09-01' = {
  name: 'log-${project}-${locationShort}'
  location: location
  properties: {
    sku: {
      name: 'PerGB2018'
    }
    retentionInDays: retentionInDays
    workspaceCapping: {
      dailyQuotaGb: dailyQuotaGb
    }
  }
}

var streams = [
  'Microsoft-ContainerLogV2' // container output, one row per line
  'Microsoft-KubePodInventory' // pods: node, status, restarts
  'Microsoft-KubeEvents' // Kubernetes events, such as failed scheduling
]

resource dcr 'Microsoft.Insights/dataCollectionRules@2023-03-11' = {
  name: 'dcr-ci-${project}-${locationShort}'
  location: location
  kind: 'Linux'
  properties: {
    dataSources: {
      extensions: [
        {
          name: 'ContainerInsightsExtension'
          extensionName: 'ContainerInsights'
          streams: streams
          extensionSettings: {
            dataCollectionSettings: {
              interval: '1m'
              namespaceFilteringMode: 'Include'
              namespaces: namespaces
              enableContainerLogV2: true
            }
          }
        }
      ]
    }
    destinations: {
      logAnalytics: [
        {
          name: 'workspace'
          workspaceResourceId: workspace.id
        }
      ]
    }
    dataFlows: [
      {
        streams: streams
        destinations: [
          'workspace'
        ]
      }
    ]
  }
}

output workspaceName string = workspace.name
@description('The workspace ID that az monitor log-analytics query expects.')
output workspaceCustomerId string = workspace.properties.customerId
output dataCollectionRuleName string = dcr.name
