param($Lab, $Params)
# Serveur DNS Windows : zone principale + redirecteur vers pfSense.
$ErrorActionPreference = 'Stop'
$zone = if ($Params.zone) { $Params.zone } else { 'labo.internal' }

Install-WindowsFeature DNS -IncludeManagementTools | Out-Null
if (-not (Get-DnsServerZone -Name $zone -ErrorAction SilentlyContinue)) {
    Add-DnsServerPrimaryZone -ZoneName $zone -ZoneFile "$zone.dns" | Out-Null
}
Add-DnsServerResourceRecordA -ZoneName $zone -Name $Lab.hostname -IPv4Address $Lab.network.ip -ErrorAction SilentlyContinue
Set-DnsServerForwarder -IPAddress $Lab.network.gateway
Write-Host "DNS actif pour la zone $zone"
