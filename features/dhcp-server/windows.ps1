param($Lab, $Params)
# Serveur DHCP Windows : installation du rôle, une étendue, ses options, puis autorisation dans Active Directory.
#
# Réseau servi : celui de la plage demandée. Le serveur peut ainsi servir un AUTRE réseau que le sien (ex. lan_client
# derrière le relais DHCP de pfSense) : l'étendue ET ses options utilisent alors l'identifiant de ce réseau-là, et le
# routeur distribué est la passerelle pfSense de ce réseau. Sans plage : le réseau de la VM, de .100 à .200.
# Réexécutable sans risque (nouvel essai de l'agent) : étendue existante réutilisée, options réappliquées.
$ErrorActionPreference = 'Stop'

function To-UInt([string]$ip) { $b = [System.Net.IPAddress]::Parse($ip).GetAddressBytes(); [Array]::Reverse($b); [BitConverter]::ToUInt32($b, 0) }
function To-Ip([uint32]$n) { $b = [BitConverter]::GetBytes($n); [Array]::Reverse($b); ([System.Net.IPAddress]$b).ToString() }
function Mask([int]$p) { [uint32](([uint64]4294967295 -shl (32 - $p)) -band 4294967295) }
# Erreur de paramètres : message clair et code 2 (l'agent ne refait pas 3 essais identiques ; un agent plus ancien
# réessaie simplement, sans autre conséquence)
function Fail-Param([string]$m) { Write-Host "ERREUR : $m"; exit 2 }

# --- réseau servi ---------------------------------------------------------------
$myIp = [string]$Lab.network.ip
if (-not $myIp) { Fail-Param "Serveur DHCP : la VM doit avoir une adresse IP fixe." }
$target = @{ name = '(réseau de la VM)'; net = (To-UInt $myIp) -band (Mask ([int]$Lab.network.prefix)); prefix = [int]$Lab.network.prefix; gateway = [string]$Lab.network.gateway }
$probe = if ($Params.range_start) { [string]$Params.range_start } elseif ($Params.range_end) { [string]$Params.range_end } else { '' }
if ($probe) {
    $found = $null
    foreach ($s in @($Lab.subnets)) {
        if (-not $s -or -not $s.cidr) { continue }
        $parts = ([string]$s.cidr).Split('/'); $p = [int]$parts[1]; $m = Mask $p
        if (((To-UInt $probe) -band $m) -eq ((To-UInt $parts[0]) -band $m)) { $found = @{ name = $s.name; net = (To-UInt $parts[0]) -band $m; prefix = $p; gateway = [string]$s.gateway } }
    }
    $known = (@($Lab.subnets) | Where-Object { $_ -and $_.cidr } | ForEach-Object { "$($_.name)=$($_.cidr)" }) -join ', '
    if ($found) { $target = $found }
    elseif (((To-UInt $probe) -band (Mask $target.prefix)) -ne $target.net) {
        if ($known) { Fail-Param "Serveur DHCP : la plage $probe n'appartient à aucun des réseaux reçus ($known)." }
        # Plan d'adressage absent de lab.json (VM créée par un lanceur plus ancien) : réseau déduit de la plage, même masque
        # que celui de la VM, passerelle = première adresse (convention de pfSense dans VM Factory)
        $n = (To-UInt $probe) -band (Mask $target.prefix)
        $target = @{ name = '(déduit de la plage)'; net = $n; prefix = $target.prefix; gateway = (To-Ip ([uint32]($n + 1))) }
        Write-Host "AVERTISSEMENT : plan d'adressage absent de lab.json (lanceur ancien ?) : réseau servi déduit de la plage, $(To-Ip ([uint32]$n))/$($target.prefix), passerelle $($target.gateway)"
    }
}
Write-Host "Plage demandée : $($Params.range_start) - $($Params.range_end) ; réseaux reçus : $((@($Lab.subnets) | Where-Object { $_ -and $_.cidr } | ForEach-Object { "$($_.name)=$($_.cidr)" }) -join ', ')"
$mask    = Mask $target.prefix
$scopeId = To-Ip ([uint32]$target.net)
$start   = if ($Params.range_start) { [string]$Params.range_start } else { To-Ip ([uint32]($target.net + 100)) }
$end     = if ($Params.range_end)   { [string]$Params.range_end }   else { To-Ip ([uint32]($target.net + 200)) }
foreach ($a in $start, $end) {
    if (((To-UInt $a) -band $mask) -ne $target.net) { Fail-Param "Serveur DHCP : $a n'est pas dans le réseau $scopeId/$($target.prefix) ($($target.name))." }
}
if ((To-UInt $end) -lt (To-UInt $start)) { Fail-Param "Serveur DHCP : début de plage ($start) après la fin ($end)." }

# --- options distribuées ----------------------------------------------------------
$ids = @($Lab.features | Where-Object { $_ } | ForEach-Object { [string]$_.id })
$adDomain = ''
foreach ($f in @($Lab.features)) { if ($f -and $f.id -eq 'ad-ds') { $adDomain = if ($f.params.domain) { [string]$f.params.domain } else { 'labo.internal' } } }
# Domaine : celui demandé, sinon celui de l'Active Directory de cette VM, sinon labo.internal
$domain = if ($Params.domain) { [string]$Params.domain } elseif ($adDomain) { $adDomain } else { 'labo.internal' }
# DNS : cette VM si elle est contrôleur de domaine ou serveur DNS, sinon le DNS de la VM (pfSense en général)
$dns = if ($ids -contains 'ad-ds' -or $ids -contains 'dns-server') { @($myIp) } else { @($Lab.network.dns | Where-Object { $_ }) }
$router = $target.gateway
Write-Host "Réseau servi : $scopeId/$($target.prefix) ($($target.name)) ; plage $start - $end ; routeur $router ; DNS $($dns -join ', ') ; domaine $domain"

# --- rôle et étendue --------------------------------------------------------------
Install-WindowsFeature DHCP -IncludeManagementTools | Out-Null
# Marque la configuration post-installation comme terminée (supprime l'avertissement du Gestionnaire de serveur)
Set-ItemProperty 'HKLM:\SOFTWARE\Microsoft\ServerManager\Roles\12' -Name ConfigurationState -Value 2 -ErrorAction SilentlyContinue
Start-Service DHCPServer -ErrorAction SilentlyContinue

$failed = @()
try {
    $scope = Get-DhcpServerv4Scope -ScopeId $scopeId -ErrorAction SilentlyContinue
    if ($scope) {
        Set-DhcpServerv4Scope -ScopeId $scopeId -StartRange $start -EndRange $end -State Active
        Write-Host "Étendue $scopeId déjà présente : réutilisée"
    } else {
        Add-DhcpServerv4Scope -Name 'LAB' -StartRange $start -EndRange $end -SubnetMask (To-Ip $mask) -State Active | Out-Null
        Write-Host "Étendue $scopeId créée"
    }
    # -Force : pas de vérification que le DNS répond déjà (il démarre parfois après nous)
    Set-DhcpServerv4OptionValue -ScopeId $scopeId -Router $router -DnsServer $dns -DnsDomain $domain -Force
    Write-Host "Options de l'étendue : 003 routeur $router, 006 DNS $($dns -join ', '), 015 domaine $domain"
} catch {
    $failed += "étendue/options : $_"
    Write-Host "ÉCHEC étendue/options : $_"
}

# --- autorisation dans Active Directory (toujours tentée, même si les options ont échoué) ---------
$cs = Get-CimInstance Win32_ComputerSystem
if ($cs.PartOfDomain) {
    $fqdn = "$($env:COMPUTERNAME).$($cs.Domain)".ToLower()
    try { Add-DhcpServerSecurityGroup -ErrorAction SilentlyContinue } catch {}
    $ok = $false
    # Juste après la promotion en contrôleur de domaine, l'AD peut mettre quelques minutes à répondre : 10 minutes au plus
    for ($i = 1; $i -le 40 -and -not $ok; $i++) {
        try {
            if (-not (Get-DhcpServerInDC -ErrorAction Stop | Where-Object { $_.DnsName -eq $fqdn -or "$($_.IPAddress)" -eq $myIp })) {
                Add-DhcpServerInDC -DnsName $fqdn -IPAddress $myIp -ErrorAction Stop
            }
            $ok = $true
            Write-Host "Serveur DHCP autorisé dans Active Directory : $fqdn ($myIp)"
        } catch {
            Write-Host "Autorisation dans l'AD, essai $i : $_ ; nouvel essai dans 15 s"
            Start-Sleep -Seconds 15
        }
    }
    if ($ok) { Restart-Service DHCPServer } else { $failed += "autorisation de $fqdn dans Active Directory impossible (l'AD ne répond pas)" }
} elseif ($ids -contains 'ad-ds') {
    # Active Directory sera installé après nous sur cette VM : autorisation au démarrage qui suit la promotion
    New-Item -ItemType Directory -Force -Path 'C:\ProgramData\LabInit\hooks' | Out-Null
    Set-Content -Path 'C:\ProgramData\LabInit\hooks\20-dhcp-authorize.ps1' -Encoding UTF8 -Value @"
param(`$Lab)
`$cs = Get-CimInstance Win32_ComputerSystem
if (-not `$cs.PartOfDomain) { return }
`$fqdn = "`$(`$env:COMPUTERNAME).`$(`$cs.Domain)".ToLower()
try { Add-DhcpServerSecurityGroup -ErrorAction SilentlyContinue } catch {}
for (`$i = 1; `$i -le 40; `$i++) {
    try { Add-DhcpServerInDC -DnsName `$fqdn -IPAddress '$myIp' -ErrorAction Stop; Write-Host "Serveur DHCP autorisé : `$fqdn"; Restart-Service DHCPServer; break }
    catch { Write-Host "Autorisation DHCP, essai `$i : `$_"; Start-Sleep -Seconds 15 }
}
"@
    Write-Host "Autorisation dans l'AD prévue après la promotion en contrôleur de domaine"
} else {
    Write-Host "Machine hors domaine : pas d'autorisation AD nécessaire"
}

if ($failed.Count) { throw ("Serveur DHCP incomplet : " + ($failed -join ' ; ')) }
Write-Host "DHCP actif : $start - $end ($scopeId/$($target.prefix))"
