// Nice Day Cloud (self-managed) on Azure: Container Apps (api, ingest, worker),
// Azure Database for PostgreSQL Flexible Server 16 on a private VNet, Key Vault
// (secrets + envelope key), Service Bus and an immutable Blob audit container.
// Deploy to Azure uses the compiled azuredeploy.json next to this file; rebuild
// it with the pinned Bicep version (see mk/b.mk) after every change.

metadata description = 'Nice Day Cloud: fleet console for niceday nodes'

@description('Owner account created at first setup.')
param adminEmail string

@description('small (~200 nodes), medium (~2,000, zone-redundant database), large (~20,000).')
@allowed(['small', 'medium', 'large'])
param size string = 'small'

@description('Image tag to run.')
param imageTag string = 'latest'

@description('Container image repository (public, multi-arch).')
param imageRepository string = 'ghcr.io/jasonmimick/niceday-cloud'

@description('Resource name prefix: lowercase letters and digits, 3-11 characters.')
@minLength(3)
@maxLength(11)
param name string = 'niceday'

@description('Region for every resource.')
param location string = resourceGroup().location

// The server admin (migration owner) password is generated per deployment and
// written straight to Key Vault: a redeploy rotates it, which is safe because only
// `cloud migrate` uses it and it reads the new value. Format meets Azure Database
// for PostgreSQL complexity rules and is URL-safe. The app logins' passwords and
// the setup token are NOT parameters: the ensureSecrets script creates them once,
// only if absent, so a redeploy (upgrade, size change) never changes them.
@secure()
param ownerPassword string = 'Nd-${replace(newGuid(), '-', '')}'

@description('Leave as is: makes migrate (idempotent) and the secret check run on every deployment.')
param deployTime string = utcNow()

var sizes = {
  small: { pgSku: 'Standard_B1ms', pgTier: 'Burstable', ha: 'Disabled', storageGb: 32, cpu: '0.25', memory: '0.5Gi', minWeb: 0, maxWeb: 3, backups: 7 }
  medium: { pgSku: 'Standard_D2ds_v5', pgTier: 'GeneralPurpose', ha: 'ZoneRedundant', storageGb: 64, cpu: '0.5', memory: '1Gi', minWeb: 1, maxWeb: 10, backups: 14 }
  large: { pgSku: 'Standard_D4ds_v5', pgTier: 'GeneralPurpose', ha: 'ZoneRedundant', storageGb: 128, cpu: '1.0', memory: '2Gi', minWeb: 2, maxWeb: 20, backups: 35 }
}
var s = sizes[size]
var suffix = uniqueString(resourceGroup().id, name)
var image = '${imageRepository}:${imageTag}'
var roles = ['api', 'ingest', 'worker', 'migrate', 'retention']
var topics = ['audit-export', 'siem', 'billing', 'email']

// Built-in role definition ids.
var rKvSecretsUser = '4633458b-17de-408a-b874-0445c86b69e6'
var rKvCryptoUser = '12338af0-0e69-4776-bea7-57ae8d297424'
var rSbSender = '69a216fc-b8fb-44d8-bc22-1f3c2cd27a39'
var rSbReceiver = '4f6d3b9b-027b-4f4c-9142-0e5a2a2247e0'
var rBlobContributor = 'ba92f5b4-2d11-453d-a403-e96b0029c9fe'
var rKvSecretsOfficer = 'b86a8fe4-44ce-4948-aee5-eccb2c155cd7'

resource logs 'Microsoft.OperationalInsights/workspaces@2023-09-01' = {
  name: '${name}-logs-${suffix}'
  location: location
  properties: {
    sku: { name: 'PerGB2018' }
    retentionInDays: 30
  }
}

resource ids 'Microsoft.ManagedIdentity/userAssignedIdentities@2023-01-31' = [for r in roles: {
  name: '${name}-${r}'
  location: location
}]

// ------------------------------------------------------------- network
resource vnet 'Microsoft.Network/virtualNetworks@2024-01-01' = {
  name: '${name}-vnet'
  location: location
  properties: {
    addressSpace: { addressPrefixes: ['10.41.0.0/16'] }
    subnets: [
      {
        name: 'apps'
        properties: {
          addressPrefix: '10.41.0.0/23'
          delegations: [{ name: 'apps', properties: { serviceName: 'Microsoft.App/environments' } }]
        }
      }
      {
        name: 'db'
        properties: {
          addressPrefix: '10.41.4.0/24'
          delegations: [{ name: 'db', properties: { serviceName: 'Microsoft.DBforPostgreSQL/flexibleServers' } }]
        }
      }
    ]
  }
}

resource pgDns 'Microsoft.Network/privateDnsZones@2020-06-01' = {
  name: '${name}-${suffix}.private.postgres.database.azure.com'
  location: 'global'
}

resource pgDnsLink 'Microsoft.Network/privateDnsZones/virtualNetworkLinks@2020-06-01' = {
  parent: pgDns
  name: 'vnet'
  location: 'global'
  properties: {
    registrationEnabled: false
    virtualNetwork: { id: vnet.id }
  }
}

// ------------------------------------------------------------ database
// Private access only (delegated subnet, no public endpoint). The admin is a
// member of azure_pg_admin (CREATEROLE), not a superuser.
resource pg 'Microsoft.DBforPostgreSQL/flexibleServers@2024-08-01' = {
  name: '${name}-pg-${suffix}'
  location: location
  sku: { name: s.pgSku, tier: s.pgTier }
  properties: {
    version: '16'
    administratorLogin: 'niceday_owner'
    administratorLoginPassword: ownerPassword
    storage: { storageSizeGB: s.storageGb, autoGrow: 'Enabled' }
    backup: { backupRetentionDays: s.backups, geoRedundantBackup: 'Disabled' }
    highAvailability: { mode: s.ha }
    network: {
      delegatedSubnetResourceId: vnet.properties.subnets[1].id
      privateDnsZoneArmResourceId: pgDns.id
      publicNetworkAccess: 'Disabled'
    }
    authConfig: { passwordAuth: 'Enabled', activeDirectoryAuth: 'Disabled' }
  }
  dependsOn: [pgDnsLink]
}

resource pgDb 'Microsoft.DBforPostgreSQL/flexibleServers/databases@2024-08-01' = {
  parent: pg
  name: 'niceday'
}

resource pgLogConnections 'Microsoft.DBforPostgreSQL/flexibleServers/configurations@2024-08-01' = {
  parent: pg
  name: 'log_connections'
  properties: { value: 'on', source: 'user-override' }
  dependsOn: [pgDb]
}

var pgUrlTail = '@${pg.properties.fullyQualifiedDomainName}:5432/niceday?sslmode=verify-full'

// ----------------------------------------------------------- Key Vault
resource kv 'Microsoft.KeyVault/vaults@2023-07-01' = {
  name: take('${name}kv${suffix}', 24)
  location: location
  properties: {
    tenantId: subscription().tenantId
    sku: { family: 'A', name: 'standard' }
    enableRbacAuthorization: true
    enableSoftDelete: true
    softDeleteRetentionInDays: 90
    enablePurgeProtection: true
    publicNetworkAccess: 'Enabled'
  }
}

resource cellKey 'Microsoft.KeyVault/vaults/keys@2023-07-01' = {
  parent: kv
  name: 'cell'
  properties: {
    kty: 'RSA'
    keySize: 3072
    keyOps: ['wrapKey', 'unwrapKey']
    rotationPolicy: {
      attributes: { expiryTime: 'P2Y' }
      lifetimeActions: [{ trigger: { timeAfterCreate: 'P1Y' }, action: { type: 'rotate' } }]
    }
  }
}

resource secOwner 'Microsoft.KeyVault/vaults/secrets@2023-07-01' = {
  parent: kv
  name: 'db-owner'
  properties: { value: 'postgres://niceday_owner:${ownerPassword}${pgUrlTail}' }
}
// Created once by ensureSecrets (below), never overwritten by a redeploy.
resource secApi 'Microsoft.KeyVault/vaults/secrets@2023-07-01' existing = {
  parent: kv
  name: 'db-api'
}
resource secWorker 'Microsoft.KeyVault/vaults/secrets@2023-07-01' existing = {
  parent: kv
  name: 'db-worker'
}
resource secRetention 'Microsoft.KeyVault/vaults/secrets@2023-07-01' existing = {
  parent: kv
  name: 'db-retention'
}
resource secSetup 'Microsoft.KeyVault/vaults/secrets@2023-07-01' existing = {
  parent: kv
  name: 'setup-token'
}
// Cell key for hashed report paths (NICEDAY_PATH_KEY_SECRET). Created once;
// never rotate it (stored path hashes would change).
resource secPathKey 'Microsoft.KeyVault/vaults/secrets@2023-07-01' existing = {
  parent: kv
  name: 'path-key'
}

// Writes the login URLs and the setup token only if they do not exist yet.
// Values are generated inside the script container, passed to az by file (not
// argv) and never printed or returned as outputs.
resource secretsWriter 'Microsoft.ManagedIdentity/userAssignedIdentities@2023-01-31' = {
  name: '${name}-secrets-writer'
  location: location
}
resource raSecretsWriter 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  scope: kv
  name: guid(kv.id, 'secrets-writer', rKvSecretsOfficer)
  properties: { principalId: secretsWriter.properties.principalId, principalType: 'ServicePrincipal', roleDefinitionId: subscriptionResourceId('Microsoft.Authorization/roleDefinitions', rKvSecretsOfficer) }
}
resource ensureSecrets 'Microsoft.Resources/deploymentScripts@2023-08-01' = {
  name: '${name}-ensure-secrets'
  location: location
  kind: 'AzureCLI'
  identity: { type: 'UserAssigned', userAssignedIdentities: { '${secretsWriter.id}': {} } }
  properties: {
    azCliVersion: '2.63.0'
    retentionInterval: 'PT1H'
    cleanupPreference: 'Always'
    timeout: 'PT20M'
    forceUpdateTag: deployTime
    environmentVariables: [
      { name: 'KV', value: kv.name }
      { name: 'PGHOST', value: pg.properties.fullyQualifiedDomainName }
    ]
    scriptContent: '''
      set -eu
      umask 077
      gen() { head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n'; }
      # 0 = exists, 1 = absent. Retries while the role assignment propagates.
      exists() {
        i=0
        while :; do
          if err=$(az keyvault secret show --vault-name "$KV" -n "$1" --query id -o tsv 2>&1 >/dev/null); then return 0; fi
          case "$err" in *SecretNotFound*|*"was not found"*) return 1 ;; esac
          i=$((i + 1))
          [ "$i" -lt 30 ] || { echo "cannot read Key Vault secret $1" >&2; exit 1; }
          sleep 10
        done
      }
      put() { # name, value on stdin
        f=$(mktemp)
        cat > "$f"
        az keyvault secret set --vault-name "$KV" -n "$1" --file "$f" --encoding utf-8 -o none
        rm -f "$f"
        echo "created $1"
      }
      url() { printf 'postgres://%s:Nd%s@%s:5432/niceday?sslmode=verify-full' "$1" "$(gen)" "$PGHOST"; }
      exists db-api || url niceday_api_login | put db-api
      exists db-worker || url niceday_worker_login | put db-worker
      exists db-retention || url niceday_retention_login | put db-retention
      exists setup-token || gen | put setup-token
      exists path-key || gen | put path-key
    '''
  }
  dependsOn: [raSecretsWriter]
}

// Each identity can read only its own secrets (role assignments on the secret).
resource raApiDb 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  scope: secApi
  name: guid(secApi.id, 'api', rKvSecretsUser)
  properties: { principalId: ids[0].properties.principalId, principalType: 'ServicePrincipal', roleDefinitionId: subscriptionResourceId('Microsoft.Authorization/roleDefinitions', rKvSecretsUser) }
  dependsOn: [ensureSecrets]
}
resource raApiSetup 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  scope: secSetup
  name: guid(secSetup.id, 'api', rKvSecretsUser)
  properties: { principalId: ids[0].properties.principalId, principalType: 'ServicePrincipal', roleDefinitionId: subscriptionResourceId('Microsoft.Authorization/roleDefinitions', rKvSecretsUser) }
  dependsOn: [ensureSecrets]
}
resource raApiPathKey 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  scope: secPathKey
  name: guid(secPathKey.id, 'api', rKvSecretsUser)
  properties: { principalId: ids[0].properties.principalId, principalType: 'ServicePrincipal', roleDefinitionId: subscriptionResourceId('Microsoft.Authorization/roleDefinitions', rKvSecretsUser) }
  dependsOn: [ensureSecrets]
}
resource raIngestPathKey 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  scope: secPathKey
  name: guid(secPathKey.id, 'ingest', rKvSecretsUser)
  properties: { principalId: ids[1].properties.principalId, principalType: 'ServicePrincipal', roleDefinitionId: subscriptionResourceId('Microsoft.Authorization/roleDefinitions', rKvSecretsUser) }
  dependsOn: [ensureSecrets]
}
resource raIngestDb 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  scope: secApi
  name: guid(secApi.id, 'ingest', rKvSecretsUser)
  properties: { principalId: ids[1].properties.principalId, principalType: 'ServicePrincipal', roleDefinitionId: subscriptionResourceId('Microsoft.Authorization/roleDefinitions', rKvSecretsUser) }
  dependsOn: [ensureSecrets]
}
resource raWorkerDb 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  scope: secWorker
  name: guid(secWorker.id, 'worker', rKvSecretsUser)
  properties: { principalId: ids[2].properties.principalId, principalType: 'ServicePrincipal', roleDefinitionId: subscriptionResourceId('Microsoft.Authorization/roleDefinitions', rKvSecretsUser) }
  dependsOn: [ensureSecrets]
}
resource raRetentionDb 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  scope: secRetention
  name: guid(secRetention.id, 'retention', rKvSecretsUser)
  properties: { principalId: ids[4].properties.principalId, principalType: 'ServicePrincipal', roleDefinitionId: subscriptionResourceId('Microsoft.Authorization/roleDefinitions', rKvSecretsUser) }
  dependsOn: [ensureSecrets]
}
resource raMigrateOwner 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  scope: secOwner
  name: guid(secOwner.id, 'migrate', rKvSecretsUser)
  properties: { principalId: ids[3].properties.principalId, principalType: 'ServicePrincipal', roleDefinitionId: subscriptionResourceId('Microsoft.Authorization/roleDefinitions', rKvSecretsUser) }
}
resource raMigrateApi 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  scope: secApi
  name: guid(secApi.id, 'migrate', rKvSecretsUser)
  properties: { principalId: ids[3].properties.principalId, principalType: 'ServicePrincipal', roleDefinitionId: subscriptionResourceId('Microsoft.Authorization/roleDefinitions', rKvSecretsUser) }
  dependsOn: [ensureSecrets]
}
resource raMigrateWorker 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  scope: secWorker
  name: guid(secWorker.id, 'migrate', rKvSecretsUser)
  properties: { principalId: ids[3].properties.principalId, principalType: 'ServicePrincipal', roleDefinitionId: subscriptionResourceId('Microsoft.Authorization/roleDefinitions', rKvSecretsUser) }
  dependsOn: [ensureSecrets]
}
resource raMigrateRetention 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  scope: secRetention
  name: guid(secRetention.id, 'migrate', rKvSecretsUser)
  properties: { principalId: ids[3].properties.principalId, principalType: 'ServicePrincipal', roleDefinitionId: subscriptionResourceId('Microsoft.Authorization/roleDefinitions', rKvSecretsUser) }
  dependsOn: [ensureSecrets]
}
// The person deploying can read the setup token (and nothing else).
resource raDeployerSetup 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  scope: secSetup
  name: guid(secSetup.id, deployer().objectId, rKvSecretsUser)
  properties: { principalId: deployer().objectId, roleDefinitionId: subscriptionResourceId('Microsoft.Authorization/roleDefinitions', rKvSecretsUser) }
  dependsOn: [ensureSecrets]
}
resource raKeyApi 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  scope: cellKey
  name: guid(cellKey.id, 'api', rKvCryptoUser)
  properties: { principalId: ids[0].properties.principalId, principalType: 'ServicePrincipal', roleDefinitionId: subscriptionResourceId('Microsoft.Authorization/roleDefinitions', rKvCryptoUser) }
}
resource raKeyWorker 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  scope: cellKey
  name: guid(cellKey.id, 'worker', rKvCryptoUser)
  properties: { principalId: ids[2].properties.principalId, principalType: 'ServicePrincipal', roleDefinitionId: subscriptionResourceId('Microsoft.Authorization/roleDefinitions', rKvCryptoUser) }
}

// ---------------------------------------------------------- Service Bus
resource sb 'Microsoft.ServiceBus/namespaces@2024-01-01' = {
  name: '${name}-sb-${suffix}'
  location: location
  sku: { name: 'Basic', tier: 'Basic' }
  properties: {
    disableLocalAuth: true
    minimumTlsVersion: '1.2'
  }
}

resource queues 'Microsoft.ServiceBus/namespaces/queues@2024-01-01' = [for t in topics: {
  parent: sb
  name: '${name}-${t}'
  properties: {
    lockDuration: 'PT2M'
    maxDeliveryCount: 5
    deadLetteringOnMessageExpiration: true
    defaultMessageTimeToLive: 'P14D'
  }
}]

resource raSbApiSend 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  scope: sb
  name: guid(sb.id, 'api', rSbSender)
  properties: { principalId: ids[0].properties.principalId, principalType: 'ServicePrincipal', roleDefinitionId: subscriptionResourceId('Microsoft.Authorization/roleDefinitions', rSbSender) }
}
resource raSbWorkerSend 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  scope: sb
  name: guid(sb.id, 'worker', rSbSender)
  properties: { principalId: ids[2].properties.principalId, principalType: 'ServicePrincipal', roleDefinitionId: subscriptionResourceId('Microsoft.Authorization/roleDefinitions', rSbSender) }
}
resource raSbWorkerReceive 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  scope: sb
  name: guid(sb.id, 'worker', rSbReceiver)
  properties: { principalId: ids[2].properties.principalId, principalType: 'ServicePrincipal', roleDefinitionId: subscriptionResourceId('Microsoft.Authorization/roleDefinitions', rSbReceiver) }
}

// --------------------------------------------------------- audit archive
resource audit 'Microsoft.Storage/storageAccounts@2023-05-01' = {
  name: take('${name}aud${suffix}', 24)
  location: location
  sku: { name: 'Standard_ZRS' }
  kind: 'StorageV2'
  properties: {
    minimumTlsVersion: 'TLS1_2'
    supportsHttpsTrafficOnly: true
    allowBlobPublicAccess: false
    allowSharedKeyAccess: false
    defaultToOAuthAuthentication: true
    immutableStorageWithVersioning: { enabled: true }
  }
}

resource auditBlobs 'Microsoft.Storage/storageAccounts/blobServices@2023-05-01' = {
  parent: audit
  name: 'default'
  properties: {
    isVersioningEnabled: true
    deleteRetentionPolicy: { enabled: true, days: 30 }
    containerDeleteRetentionPolicy: { enabled: true, days: 30 }
  }
}

resource auditContainer 'Microsoft.Storage/storageAccounts/blobServices/containers@2023-05-01' = {
  parent: auditBlobs
  name: 'audit'
  properties: {
    publicAccess: 'None'
    immutableStorageWithVersioning: { enabled: true }
  }
}

resource raAuditWorker 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  scope: auditContainer
  name: guid(auditContainer.id, 'worker', rBlobContributor)
  properties: { principalId: ids[2].properties.principalId, principalType: 'ServicePrincipal', roleDefinitionId: subscriptionResourceId('Microsoft.Authorization/roleDefinitions', rBlobContributor) }
}

// -------------------------------------------------------- Container Apps
resource env 'Microsoft.App/managedEnvironments@2024-03-01' = {
  name: '${name}-env'
  location: location
  properties: {
    appLogsConfiguration: {
      destination: 'log-analytics'
      logAnalyticsConfiguration: { customerId: logs.properties.customerId, sharedKey: logs.listKeys().primarySharedKey }
    }
    vnetConfiguration: { infrastructureSubnetId: vnet.properties.subnets[0].id, internal: false }
    workloadProfiles: [{ name: 'Consumption', workloadProfileType: 'Consumption' }]
    zoneRedundant: size != 'small'
  }
}

var publicUrl = 'https://${name}-api.${env.properties.defaultDomain}'
var ingestUrl = 'https://${name}-ingest.${env.properties.defaultDomain}'
var baseEnv = [
  { name: 'NICEDAY_CLOUD', value: 'azure' }
  { name: 'NICEDAY_CELL', value: 'self' }
  { name: 'NICEDAY_ADDR', value: ':8080' }
  { name: 'NICEDAY_AZURE_KEY_VAULT_URL', value: kv.properties.vaultUri }
]
var roleEnv = {
  api: [
    { name: 'NICEDAY_DB_SECRET', value: secApi.name }
    { name: 'NICEDAY_SETUP_TOKEN_SECRET', value: secSetup.name }
    { name: 'NICEDAY_PATH_KEY_SECRET', value: secPathKey.name }
    { name: 'NICEDAY_KMS_KEY', value: '${kv.properties.vaultUri}keys/cell' }
    { name: 'NICEDAY_AZURE_SERVICEBUS_NAMESPACE', value: '${sb.name}.servicebus.windows.net' }
    { name: 'NICEDAY_QUEUE_PREFIX', value: '${name}-' }
    { name: 'NICEDAY_ADMIN_EMAIL', value: adminEmail }
    { name: 'NICEDAY_PUBLIC_URL', value: publicUrl }
    { name: 'NICEDAY_INGEST_URL', value: ingestUrl }
    { name: 'NICEDAY_CLIENT_IP_HEADER', value: 'X-Forwarded-For' }
  ]
  ingest: [
    { name: 'NICEDAY_DB_SECRET', value: secApi.name }
    { name: 'NICEDAY_PATH_KEY_SECRET', value: secPathKey.name }
    { name: 'NICEDAY_CLIENT_IP_HEADER', value: 'X-Forwarded-For' }
  ]
  worker: [
    { name: 'NICEDAY_DB_SECRET', value: secWorker.name }
    { name: 'NICEDAY_KMS_KEY', value: '${kv.properties.vaultUri}keys/cell' }
    { name: 'NICEDAY_AZURE_STORAGE_ACCOUNT', value: audit.name }
    { name: 'NICEDAY_AUDIT_BUCKET', value: auditContainer.name }
    { name: 'NICEDAY_AZURE_SERVICEBUS_NAMESPACE', value: '${sb.name}.servicebus.windows.net' }
    { name: 'NICEDAY_QUEUE_PREFIX', value: '${name}-' }
  ]
  migrate: [
    { name: 'NICEDAY_DB_SECRET', value: secOwner.name }
    { name: 'NICEDAY_API_DB_SECRET', value: secApi.name }
    { name: 'NICEDAY_WORKER_DB_SECRET', value: secWorker.name }
    { name: 'NICEDAY_RETENTION_DB_SECRET', value: secRetention.name }
  ]
  retention: [
    { name: 'NICEDAY_DB_SECRET', value: secRetention.name }
  ]
}

resource jobs 'Microsoft.App/jobs@2024-03-01' = [for (j, i) in ['migrate', 'retention']: {
  name: '${name}-${j}'
  location: location
  identity: { type: 'UserAssigned', userAssignedIdentities: { '${ids[i + 3].id}': {} } }
  properties: {
    environmentId: env.id
    workloadProfileName: 'Consumption'
    configuration: {
      triggerType: j == 'migrate' ? 'Manual' : 'Schedule'
      manualTriggerConfig: j == 'migrate' ? { parallelism: 1, replicaCompletionCount: 1 } : null
      scheduleTriggerConfig: j == 'retention' ? { cronExpression: '17 3 * * *', parallelism: 1, replicaCompletionCount: 1 } : null
      replicaTimeout: 900
      replicaRetryLimit: 1
    }
    template: {
      containers: [
        {
          name: 'app'
          image: image
          args: j == 'migrate' ? ['migrate', 'up'] : ['retention']
          resources: { cpu: json('0.25'), memory: '0.5Gi' }
          env: concat(baseEnv, roleEnv[j], [{ name: 'AZURE_CLIENT_ID', value: ids[i + 3].properties.clientId }])
        }
      ]
    }
  }
  dependsOn: [raMigrateOwner, raMigrateApi, raMigrateWorker, raMigrateRetention, raRetentionDb, pgDb]
}]

// Runs `cloud migrate up` once per deployment and waits for it, before the
// apps start. Its identity may only start that one job.
resource runner 'Microsoft.ManagedIdentity/userAssignedIdentities@2023-01-31' = {
  name: '${name}-migrate-runner'
  location: location
}

// Start and watch jobs, nothing else (Contributor could change the job's image).
resource runnerRole 'Microsoft.Authorization/roleDefinitions@2022-04-01' = {
  name: guid(resourceGroup().id, name, 'niceday-migrate-runner')
  properties: {
    roleName: 'Nice Day migrate runner (${resourceGroup().name}/${name})'
    description: 'Start a Container Apps job and read its executions.'
    type: 'CustomRole'
    assignableScopes: [resourceGroup().id]
    permissions: [
      { actions: ['Microsoft.App/jobs/read', 'Microsoft.App/jobs/*/read', 'Microsoft.App/jobs/start/action'] }
    ]
  }
}

resource raRunner 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  scope: jobs[0]
  name: guid(jobs[0].id, 'runner', runnerRole.id)
  properties: { principalId: runner.properties.principalId, principalType: 'ServicePrincipal', roleDefinitionId: runnerRole.id }
}

resource migrateRun 'Microsoft.Resources/deploymentScripts@2023-08-01' = {
  name: '${name}-migrate-run'
  location: location
  kind: 'AzureCLI'
  identity: { type: 'UserAssigned', userAssignedIdentities: { '${runner.id}': {} } }
  properties: {
    azCliVersion: '2.63.0'
    retentionInterval: 'PT1H'
    cleanupPreference: 'Always'
    timeout: 'PT30M'
    forceUpdateTag: deployTime
    environmentVariables: [
      { name: 'JOB', value: jobs[0].name }
      { name: 'RG', value: resourceGroup().name }
    ]
    scriptContent: '''
      set -eu
      exe=$(az containerapp job start -n "$JOB" -g "$RG" --query name -o tsv)
      for i in $(seq 1 90); do
        st=$(az containerapp job execution show -n "$JOB" -g "$RG" --job-execution-name "$exe" --query properties.status -o tsv)
        case "$st" in
          Succeeded) echo "migrate ok"; exit 0 ;;
          Failed|Stopped|Degraded) echo "migrate $st: see the job's logs in Log Analytics" >&2; exit 1 ;;
        esac
        sleep 10
      done
      echo "migrate did not finish in 15 minutes" >&2; exit 1
    '''
  }
  dependsOn: [raRunner]
}

var appRoles = ['api', 'ingest', 'worker']
resource apps 'Microsoft.App/containerApps@2024-03-01' = [for (r, i) in appRoles: {
  name: '${name}-${r}'
  location: location
  identity: { type: 'UserAssigned', userAssignedIdentities: { '${ids[i].id}': {} } }
  properties: {
    environmentId: env.id
    workloadProfileName: 'Consumption'
    configuration: {
      activeRevisionsMode: 'Single'
      ingress: r == 'worker' ? null : {
        external: true
        targetPort: 8080
        transport: 'http'
        allowInsecure: false
      }
    }
    template: {
      containers: [
        {
          name: 'app'
          image: image
          args: [r]
          resources: { cpu: json(s.cpu), memory: s.memory }
          env: concat(baseEnv, roleEnv[r], [{ name: 'AZURE_CLIENT_ID', value: ids[i].properties.clientId }])
          probes: [
            { type: 'Startup', httpGet: { path: '/healthz', port: 8080 }, periodSeconds: 5, failureThreshold: 24 }
            { type: 'Liveness', httpGet: { path: '/healthz', port: 8080 }, periodSeconds: 30 }
          ]
        }
      ]
      scale: {
        minReplicas: r == 'worker' ? 1 : s.minWeb
        maxReplicas: r == 'worker' ? 1 : s.maxWeb
      }
    }
  }
  dependsOn: [migrateRun, raApiDb, raApiSetup, raApiPathKey, raIngestPathKey, raIngestDb, raWorkerDb, raKeyApi, raKeyWorker, raSbApiSend, raSbWorkerSend, raSbWorkerReceive, raAuditWorker]
}]

output consoleUrl string = publicUrl
output ingestUrl string = ingestUrl
output setupTokenSecret string = '${environment().portal}/#@${tenant().tenantId}/asset/Microsoft_Azure_KeyVault/Secret/${secSetup.properties.secretUri}'
output setupTokenCommand string = 'az keyvault secret show --vault-name ${kv.name} --name setup-token --query value -o tsv'
output auditStorageAccount string = audit.name
