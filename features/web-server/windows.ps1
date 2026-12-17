param($Lab, $Params)
$ErrorActionPreference = 'Stop'
Install-WindowsFeature Web-Server -IncludeManagementTools | Out-Null
Set-Content -Path 'C:\inetpub\wwwroot\index.html' -Encoding UTF8 -Value "<!doctype html><meta charset='utf-8'><title>$($Lab.hostname)</title><h1>Serveur web de $($Lab.hostname)</h1><p>Adresse IP : $($Lab.network.ip)</p><p>Laboratoire : $($Lab.lab)</p>"
Get-NetFirewallRule -DisplayGroup 'World Wide Web Services (HTTP)' -ErrorAction SilentlyContinue | Enable-NetFirewallRule
