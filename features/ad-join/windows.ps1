param($Lab, $Params)
# Jonction au domaine. Se termine par « exit 3010 » : l'agent redémarre la VM.
$ErrorActionPreference = 'Stop'
$domain = if ($Params.domain) { $Params.domain } else { 'labo.internal' }
$user   = if ($Params.user) { $Params.user } else { 'Administrateur' }
$pass   = if ($Params.password) { $Params.password } else { [string]$Lab.admin_password }

if ((Get-CimInstance Win32_ComputerSystem).PartOfDomain) { Write-Host 'Déjà dans un domaine.'; exit 0 }

if ($Params.dc_ip) {
    $nic = Get-NetAdapter -Physical | Sort-Object { $_.Status -ne 'Up' }, InterfaceIndex | Select-Object -First 1
    Set-DnsClientServerAddress -InterfaceIndex $nic.InterfaceIndex -ServerAddresses @($Params.dc_ip)
}

# Le contrôleur de domaine met plusieurs minutes à être prêt : on attend (15 min max)
$ready = $false
for ($i = 0; $i -lt 90; $i++) {
    try { if (Resolve-DnsName -Name "_ldap._tcp.dc._msdcs.$domain" -Type SRV -ErrorAction Stop) { $ready = $true; break } } catch {}
    Start-Sleep -Seconds 10
}
if (-not $ready) { throw "Le domaine $domain ne répond pas (DNS). Le contrôleur est-il démarré et l'IP du DNS correcte ?" }

# Le DNS répond avant que les services du contrôleur soient tous prêts : on attend aussi LDAP (389) et Kerberos (88),
# pour ne pas échouer puis attendre 60 s avant le nouvel essai de l'agent.
function Test-Port([string]$h, [int]$p) {
    try { $c = New-Object Net.Sockets.TcpClient; $ok = $c.ConnectAsync($h, $p).Wait(2000); $c.Close(); return $ok } catch { return $false }
}
$dc = $Params.dc_ip
if (-not $dc) { try { $dc = (Resolve-DnsName -Name "_ldap._tcp.dc._msdcs.$domain" -Type SRV -ErrorAction Stop | Where-Object { $_.Type -eq 'SRV' } | Select-Object -First 1).NameTarget } catch {} }
if ($dc) {
    for ($i = 0; $i -lt 60; $i++) { if ((Test-Port $dc 389) -and (Test-Port $dc 88)) { break }; Start-Sleep -Seconds 5 }
}

# Compte administrateur du domaine : son nom dépend de la langue du contrôleur (« Administrateur » en français,
# « Administrator » en anglais). Avec le compte par défaut, on essaie les deux.
$users = if ($user -in @('', 'Administrateur', 'Administrator')) { @('Administrateur', 'Administrator') } else { @($user) }
$last = $null
# Erreurs passagères (contrôleur pas encore tout à fait prêt) : nouvel essai ici toutes les 15 s pendant 5 minutes,
# au lieu de laisser l'agent attendre 60 s entre deux essais.
foreach ($u in $users) {
    $cred = New-Object System.Management.Automation.PSCredential("$domain\$u", (ConvertTo-SecureString $pass -AsPlainText -Force))
    $badAuth = $false
    for ($t = 1; $t -le 20; $t++) {
        try {
            Add-Computer -DomainName $domain -Credential $cred -Force -ErrorAction Stop
            Write-Host "Machine jointe au domaine $domain (compte $domain\$u, essai $t)"
            exit 3010
        } catch {
            $last = $_
            $msg = "$_"
            if ($msg -match '1326|0x8007052E|mot de passe est incorrect|user name or password is incorrect|unknown user name') {
                Write-Host "Compte introuvable ou mot de passe incorrect pour $domain\$u"
                $badAuth = $true
                break
            }
            if ($t -eq 20) { throw }   # toujours en échec : l'agent réessaiera plus tard
            Write-Host "Essai $t : $msg ; nouvel essai dans 15 s"
            Start-Sleep -Seconds 15
        }
    }
    if (-not $badAuth) { break }
}
throw "Jonction impossible : compte introuvable ou mot de passe incorrect ($(($users | ForEach-Object { "$domain\$_" }) -join ', ')). Vérifiez le compte et le mot de passe de l'administrateur du domaine. Détail : $last"
