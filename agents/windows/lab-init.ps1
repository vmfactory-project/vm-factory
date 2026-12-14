# lab-init.ps1 : agent de première configuration d'une VM Windows (PowerShell 5.1).
#
# Lancé à CHAQUE démarrage par une tâche planifiée (compte SYSTEM, voir install-agent.ps1).
# Le lanceur étudiant attache un CD nommé LABCFG contenant lab.json et feature-<id>.ps1.
#
# Déroulement (reprend automatiquement après chaque redémarrage) :
#   1. attendre la fin de l'OOBE (après sysprep)
#   2. nouvelle instance ? -> copier la config du CD dans C:\ProgramData\LabInit\current
#   3. phase "base"     : outils invités (VMware Tools / Guest Additions), mot de passe, IP, nom de la machine
#   4. phase "features" : exécuter chaque fonctionnalité demandée (ad-ds, dhcp-server, …)
#      « exit 2 » : erreur de paramètres (déterministe), pas de nouvel essai.
#      Un script de fonctionnalité qui se termine par « exit 3010 » demande un redémarrage ; l'agent redémarre
#      puis continue avec la fonctionnalité suivante au démarrage d'après.

$ErrorActionPreference = 'Stop'
$Root = 'C:\ProgramData\LabInit'
$Cur  = Join-Path $Root 'current'
$Log  = Join-Path $Root 'lab-init.log'
New-Item -ItemType Directory -Force -Path $Root, $Cur | Out-Null
# Accents lisibles dans lab-init.log : la sortie des scripts (*>> $Log) en UTF-8, comme les lignes écrites par Log
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
$OutputEncoding = [System.Text.Encoding]::UTF8
$PSDefaultParameterValues['Out-File:Encoding'] = 'utf8'

# Suivi pour le lanceur : une ligne par étape sur le port série COM1 (l'hôte la lit dans un fichier).
# Sans effet (et sans erreur) si la VM n'a pas de port série.
$script:StepTotal = 0
function Send-Status([string]$kind, [int]$step, [string]$text) {
    try {
        $p = New-Object System.IO.Ports.SerialPort 'COM1', 115200, 'None', 8, 'One'
        $p.Encoding = [System.Text.Encoding]::UTF8
        $p.WriteTimeout = 2000
        $p.Open()
        $p.WriteLine("LF|$kind|$step|$($script:StepTotal)|$text")
        $p.Close()
    } catch { }
}
$FeatureNames = @{ 'ad-ds' = 'Active Directory'; 'ad-join' = 'Jonction au domaine'; 'dhcp-server' = 'Serveur DHCP'; 'dns-server' = 'Serveur DNS'; 'web-server' = 'Serveur web'; 'default-account' = 'Compte de connexion'; 'guest-tools' = 'Outils invités' }

function Log([string]$m) { "$(Get-Date -Format 's')  $m" | Add-Content -Path $Log -Encoding UTF8 }
function Done([string]$n) { Test-Path (Join-Path $Root "done-$n") }
function MarkDone([string]$n) { Set-Content -Path (Join-Path $Root "done-$n") -Value (Get-Date -Format 's') }

Log '--- démarrage de lab-init'
Send-Status 'STEP' 0 'Démarrage de la VM'

# 1. Attendre la fin de l'OOBE (premier démarrage après sysprep) : renommer/redémarrer pendant l'OOBE la casserait.
$deadline = (Get-Date).AddMinutes(20)
while ((Get-Date) -lt $deadline) {
    # L'état de l'image se trouve dans SOFTWARE\...\Setup\State (et non SYSTEM\Setup\State, qui n'existe pas)
    $st = Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Setup\State' -ErrorAction SilentlyContinue
    $sp = Get-ItemProperty 'HKLM:\SYSTEM\Setup' -ErrorAction SilentlyContinue
    if ($st.ImageState -eq 'IMAGE_STATE_COMPLETE' -and $sp.SystemSetupInProgress -eq 0) { break }
    Start-Sleep -Seconds 5
}

# 2. Chercher le CD de configuration
function Find-ConfigDrive {
    $tries = if (Test-Path (Join-Path $Root 'instance-id')) { 5 } else { 90 }   # VM déjà configurée : attente courte
    for ($i = 0; $i -lt $tries; $i++) {
        $v = Get-Volume -ErrorAction SilentlyContinue | Where-Object { $_.FileSystemLabel -eq 'LABCFG' -and $_.DriveLetter }
        if ($v) { return ('{0}:\' -f $v.DriveLetter) }
        Start-Sleep -Seconds 1
    }
    return $null
}

$cd = Find-ConfigDrive
if ($cd) {
    $new = (Get-Content (Join-Path $cd 'lab.json') -Raw -Encoding UTF8 | ConvertFrom-Json).instance_id
    $oldFile = Join-Path $Root 'instance-id'
    $old = if (Test-Path $oldFile) { (Get-Content $oldFile -Raw).Trim() } else { '' }
    if ($new -ne $old) {
        Log "Nouvelle instance $new : copie de la configuration"
        Get-ChildItem $Cur -Force -ErrorAction SilentlyContinue | Remove-Item -Force -Recurse
        Get-ChildItem $Root -Filter 'done-*' -ErrorAction SilentlyContinue | Remove-Item -Force
        Copy-Item (Join-Path $cd '*') $Cur -Force
        Set-Content -Path $oldFile -Value $new
    }
} else {
    Log 'Aucun CD LABCFG'
}

$cfgFile = Join-Path $Cur 'lab.json'
if (-not (Test-Path $cfgFile)) { Log 'Rien à configurer.'; Send-Status 'DONE' 0 'Terminé'; exit 0 }
$Lab = Get-Content $cfgFile -Raw -Encoding UTF8 | ConvertFrom-Json
$script:StepTotal = 1 + @($Lab.features | Where-Object { $_ }).Count   # 1 étape de base + 1 par fonctionnalité

# 3. Phase base ------------------------------------------------------------
function Install-GuestTools {
    $model = (Get-CimInstance Win32_ComputerSystem).Model
    $tools = 'C:\LabTools'
    if ($model -match 'VMware') {
        $setup = Join-Path $tools 'vmware\setup64.exe'
        if (Test-Path $setup) {
            Log 'Installation de VMware Tools'
            Start-Process $setup -ArgumentList '/S /v "/qn REBOOT=R"' -Wait
            return $true
        }
    } elseif ($model -match 'VirtualBox') {
        $setup = Join-Path $tools 'vbox\VBoxWindowsAdditions.exe'
        if (Test-Path $setup) {
            Log 'Installation des Guest Additions VirtualBox'
            $cert = Get-ChildItem (Join-Path $tools 'vbox\cert') -Filter 'vbox*.cer' -ErrorAction SilentlyContinue | Select-Object -First 1
            $certutil = Join-Path $tools 'vbox\cert\VBoxCertUtil.exe'
            if ($cert -and (Test-Path $certutil)) { & $certutil add-trusted-publisher $cert.FullName --root $cert.FullName | Out-Null }
            Start-Process $setup -ArgumentList '/S' -Wait
            return $true
        }
    }
    Log "Pas d'outils invités à installer (modèle : $model)"
    return $false
}

if (-not (Done 'base')) {
    $reboot = $false
    Send-Status 'STEP' 0 'Nom, réseau et mot de passe'

    if (-not (Done 'tools')) {
        try { if (Install-GuestTools) { $reboot = $true } } catch { Log "Outils invités : $_" }
        MarkDone 'tools'
    }

    # Mot de passe du compte principal
    if ($Lab.admin_password -and $Lab.user) {
        try { net user $Lab.user $Lab.admin_password | Out-Null; Log "Mot de passe de $($Lab.user) défini" }
        catch { Log "Mot de passe : $_" }
    }

    # Réseau : une seule carte attendue
    try {
        $nic = Get-NetAdapter -Physical | Sort-Object { $_.Status -ne 'Up' }, InterfaceIndex | Select-Object -First 1
        $idx = $nic.InterfaceIndex
        if ($Lab.network.mode -eq 'static') {
            Log "IP statique $($Lab.network.ip)/$($Lab.network.prefix) via $($Lab.network.gateway)"
            Set-NetIPInterface -InterfaceIndex $idx -Dhcp Disabled
            Get-NetIPAddress -InterfaceIndex $idx -AddressFamily IPv4 -ErrorAction SilentlyContinue | Remove-NetIPAddress -Confirm:$false -ErrorAction SilentlyContinue
            Get-NetRoute -InterfaceIndex $idx -DestinationPrefix '0.0.0.0/0' -ErrorAction SilentlyContinue | Remove-NetRoute -Confirm:$false -ErrorAction SilentlyContinue
            New-NetIPAddress -InterfaceIndex $idx -IPAddress $Lab.network.ip -PrefixLength $Lab.network.prefix -DefaultGateway $Lab.network.gateway | Out-Null
            Set-DnsClientServerAddress -InterfaceIndex $idx -ServerAddresses @($Lab.network.dns)
        } else {
            Log 'IP automatique (DHCP)'
            Set-NetIPInterface -InterfaceIndex $idx -Dhcp Enabled
            Set-DnsClientServerAddress -InterfaceIndex $idx -ResetServerAddresses
        }
        Set-NetConnectionProfile -InterfaceIndex $idx -NetworkCategory Private -ErrorAction SilentlyContinue
    } catch { Log "Réseau : $_" }

    # Nom de la machine
    if ($env:COMPUTERNAME -ne $Lab.hostname.ToUpper()) {
        try { Rename-Computer -NewName $Lab.hostname -Force; Log "Renommée en $($Lab.hostname)"; $reboot = $true }
        catch { Log "Renommage : $_" }
    }

    MarkDone 'base'
    if ($reboot) { Log 'Redémarrage (phase base terminée)'; Send-Status 'STEP' 1 'Redémarrage'; Restart-Computer -Force; exit 0 }
}

# 3b. Scripts "hooks" déposés par une fonctionnalité pour s'exécuter une fois, au démarrage suivant
#     (ex. ad-ds : configurer le redirecteur DNS quand le service existe enfin).
$hookDir = Join-Path $Root 'hooks'
if (Test-Path $hookDir) {
    Get-ChildItem $hookDir -Filter '*.ps1' | Sort-Object Name | ForEach-Object {
        Log "hook $($_.Name)"
        try { & $_.FullName -Lab $Lab *>> $Log } catch { Log "  hook en échec : $_" }
        Remove-Item $_.FullName -Force -ErrorAction SilentlyContinue
    }
}

# 4. Fonctionnalités -------------------------------------------------------
$n = 0
foreach ($f in @($Lab.features)) {
    if (-not $f) { continue }
    $id = $f.id
    $n++   # $n = nombre d'étapes terminées avant celle-ci (la base + les fonctionnalités précédentes)
    if (Done "feature-$id") { continue }
    $label = if ($FeatureNames.ContainsKey($id)) { $FeatureNames[$id] } else { $id }
    Send-Status 'STEP' $n "Installation : $label"
    $script = Join-Path $Cur "feature-$id.ps1"
    if (-not (Test-Path $script)) { Log "Script manquant pour $id"; continue }

    $params = @{}
    if ($f.params) { $f.params.PSObject.Properties | ForEach-Object { $params[$_.Name] = $_.Value } }

    $ok = $false
    $noRetry = $false
    for ($try = 1; $try -le 3 -and -not $ok -and -not $noRetry; $try++) {
        Log "Fonctionnalité $id (essai $try)"
        try {
            $global:LASTEXITCODE = 0
            & $script -Lab $Lab -Params $params *>> $Log
            $code = $global:LASTEXITCODE
            if ($code -eq 0 -or $code -eq 3010) { $ok = $true }
            elseif ($code -eq 2) { $noRetry = $true; throw "paramètres invalides (code 2) : pas de nouvel essai" }
            else { throw "code de sortie $code" }
        } catch {
            Log "  échec : $_"
            if ($try -lt 3 -and -not $noRetry) { Start-Sleep -Seconds 60 }
            $code = 1
        }
    }
    MarkDone "feature-$id"
    if ($ok) { Log "  $id : OK" } else { Log "  $id : ÉCHEC DÉFINITIF (voir $Log)" }
    if ($ok -and $code -eq 3010) { Log "  redémarrage demandé par $id"; Send-Status 'STEP' ($n + 1) "Redémarrage après : $label"; Restart-Computer -Force; exit 0 }
}
Log '--- lab-init terminé'
Send-Status 'DONE' $script:StepTotal 'Terminé'
