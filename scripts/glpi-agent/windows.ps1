# Agent GLPI : paquet MSI officiel (dernière version publiée sur GitHub), service Windows, inventaire envoyé tout de suite.
# Relancé : mis à jour avec la dernière version et le serveur demandé.
$ErrorActionPreference = 'Stop'
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
$srv = [string]$env:VMF_P_SERVER
if (-not $srv) { throw "Indiquez l'adresse du serveur GLPI (paramètre « Adresse du serveur GLPI »)" }
if ($srv -notmatch '^https?://') { $srv = "http://$srv" }
if (-not $srv.EndsWith('/')) { $srv += '/' }
$rel = Invoke-RestMethod -UseBasicParsing -Uri 'https://api.github.com/repos/glpi-project/glpi-agent/releases/latest'
$asset = $rel.assets | Where-Object { $_.name -like 'GLPI-Agent-*-x64.msi' } | Select-Object -First 1
if (-not $asset) { throw "Paquet MSI de l'agent GLPI introuvable pour la version $($rel.tag_name)" }
Write-Host "Agent GLPI $($rel.tag_name), serveur $srv"
$msi = Join-Path $env:TEMP $asset.name
Invoke-WebRequest -UseBasicParsing -Uri $asset.browser_download_url -OutFile $msi
$p = Start-Process msiexec.exe -Wait -PassThru -ArgumentList "/i `"$msi`" /quiet /norestart SERVER=$srv RUNNOW=1 ADD_FIREWALL_EXCEPTION=1"
Remove-Item -Force $msi -ErrorAction SilentlyContinue
if ($p.ExitCode -ne 0 -and $p.ExitCode -ne 3010) { throw "Installation de l'agent GLPI : msiexec a répondu $($p.ExitCode)" }
$svc = Get-Service -ErrorAction SilentlyContinue | Where-Object { $_.Name -like 'glpi*' -or $_.DisplayName -like 'GLPI*' } | Select-Object -First 1
if ($svc) { Write-Host "Service $($svc.DisplayName) : $($svc.Status)" } else { Write-Host "Agent installé (service non trouvé par son nom : vérifiez « GLPI Agent » dans les services)" }
