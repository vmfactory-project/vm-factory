param($Lab, $Params)
# Promotion en contrôleur de domaine (nouvelle forêt). Se termine par « exit 3010 » : l'agent redémarre la VM.
$ErrorActionPreference = 'Stop'
$domain  = if ($Params.domain) { $Params.domain } else { 'labo.internal' }
$netbios = if ($Params.netbios) { $Params.netbios } else { ($domain.Split('.')[0]).ToUpper() }
if ($netbios.Length -gt 15) { $netbios = $netbios.Substring(0, 15) }

# Déjà contrôleur de domaine (reprise après un redémarrage) : rien à faire
if ((Get-CimInstance Win32_ComputerSystem).DomainRole -ge 4) { Write-Host 'Déjà contrôleur de domaine.'; exit 0 }

# Le mot de passe devient celui de l'administrateur du domaine : la complexité est obligatoire.
$pw = [string]$Lab.admin_password
$classes = 0
foreach ($rx in '[a-z]', '[A-Z]', '[0-9]', '[^a-zA-Z0-9]') { if ($pw -cmatch $rx) { $classes++ } }
if ($pw.Length -lt 8 -or $classes -lt 3) {
    throw "Mot de passe administrateur non conforme à la complexité AD (8 caractères minimum, 3 types parmi : minuscule, majuscule, chiffre, symbole). Recréez le laboratoire avec un autre mot de passe."
}

# Un contrôleur de domaine doit utiliser son propre DNS
$nic = Get-NetAdapter -Physical | Sort-Object { $_.Status -ne 'Up' }, InterfaceIndex | Select-Object -First 1
Set-DnsClientServerAddress -InterfaceIndex $nic.InterfaceIndex -ServerAddresses @($Lab.network.ip)

Install-WindowsFeature AD-Domain-Services, DNS -IncludeManagementTools | Out-Null
$secure = ConvertTo-SecureString $pw -AsPlainText -Force
Install-ADDSForest -DomainName $domain -DomainNetbiosName $netbios -SafeModeAdministratorPassword $secure `
    -InstallDns -CreateDnsDelegation:$false -NoRebootOnCompletion -Force | Out-Null

# Après le redémarrage : redirecteur DNS vers pfSense (le service DNS n'existe pas encore avant la promotion)
New-Item -ItemType Directory -Force -Path 'C:\ProgramData\LabInit\hooks' | Out-Null
$gw = $Lab.network.gateway
Set-Content -Path 'C:\ProgramData\LabInit\hooks\10-ad-dns-forwarder.ps1' -Encoding UTF8 -Value @"
param(`$Lab)
for (`$i = 0; `$i -lt 60; `$i++) { if ((Get-Service DNS -ErrorAction SilentlyContinue).Status -eq 'Running') { break }; Start-Sleep 10 }
Start-Sleep 20
Set-DnsServerForwarder -IPAddress '$gw'
"@
exit 3010
