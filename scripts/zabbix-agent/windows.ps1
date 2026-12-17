# Agent Zabbix 2 pour Windows : MSI officiel (cdn.zabbix.com, dernière version corrective de la branche demandée),
# serveur indiqué pour les vérifications passives (Server) et actives (ServerActive), exception du pare-feu ajoutée
# par l'installeur (port 10050). Relancé : la configuration est réécrite et le service redémarré.
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'   # barre de progression : très lente, et inutile sans console
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
$srv = ([string]$env:VMF_P_SERVER).Trim()
$zv = ([string]$env:VMF_P_ZABBIX_VERSION).Trim()
if (-not $zv) { $zv = '8.0' }
if (-not $srv) { throw "Indiquez l'adresse IP du serveur Zabbix" }
if ($zv -notmatch '^\d+\.\d+$') { throw "Version de Zabbix invalide (ex. 8.0, 7.0)" }
# Nom de l'hôte dans Zabbix : celui de la VM, en minuscules (Zabbix distingue majuscules et minuscules)
$hostName = $env:COMPUTERNAME.ToLower()
$svcName = 'Zabbix Agent 2'

$svc = Get-Service -Name $svcName -ErrorAction SilentlyContinue
if (-not $svc) {
    # Dernière version corrective publiée pour Windows (ex. 8.0.3). La page d'index du CDN de Zabbix est générée en
    # JavaScript (aucun lien dans le HTML reçu) : on essaie donc les versions 8.0.0, 8.0.1… jusqu'à la première absente.
    $base = "https://cdn.zabbix.com/zabbix/binaries/stable/$zv"
    function MsiUrl([string]$v) { "$base/$v/zabbix_agent2-$v-windows-amd64-openssl.msi" }
    # Existence d'un installeur : requête GET dont on ne lit que la réponse (pas le fichier), avec un User-Agent
    # (certains CDN répondent 404 aux requêtes sans User-Agent). La réponse pour la version .0 est gardée pour le
    # message d'échec.
    $script:probe = @()
    function Exists([string]$u) {
        try {
            $req = [Net.HttpWebRequest]::Create($u); $req.Method = 'GET'; $req.Timeout = 20000
            $req.UserAgent = 'Mozilla/5.0 (Windows NT; WindowsPowerShell/5.1) VMFactory'
            $resp = $req.GetResponse(); $code = [int]$resp.StatusCode; $req.Abort(); $resp.Close()
        } catch {
            $code = 0; $msg = $_.Exception.Message
            if ($_.Exception.InnerException -and $_.Exception.InnerException.Response) { $code = [int]$_.Exception.InnerException.Response.StatusCode }
            elseif ($_.Exception.Response) { $code = [int]$_.Exception.Response.StatusCode }
            if ($script:probe.Count -lt 2) { $script:probe += "$u -> $code $msg" }
            return $false
        }
        if ($script:probe.Count -lt 2) { $script:probe += "$u -> $code" }
        return ($code -ge 200 -and $code -lt 300)
    }
    $found = @()
    for ($p = 0; $p -lt 100; $p++) {
        if (Exists (MsiUrl "$zv.$p")) { $found += $p } elseif ($found.Count -gt 0 -or $p -ge 3) { break }
    }
    # (Count et non « -not $found » : un tableau qui ne contient que 0 est considéré comme faux par PowerShell)
    # Repli : la version .0 existe toujours, on la tente directement (méthode de téléchargement habituelle)
    if ($found.Count -eq 0) { $found = @(0); Write-Host "Recherche de la dernière version impossible ($($script:probe -join ' | ')) : essai de $zv.0" }
    $msi = $null
    $script:lastErr = ''
    foreach ($p in ($found | Sort-Object -Descending)) {
        $v = "$zv.$p"
        $file = Join-Path $env:TEMP "zabbix_agent2-$v.msi"
        try { Invoke-WebRequest -UseBasicParsing -Uri (MsiUrl $v) -OutFile $file; $msi = $file; break } catch { $script:lastErr = "$(MsiUrl $v) : $($_.Exception.Message)" }
    }
    if (-not $msi) { throw "Téléchargement de l'agent Zabbix $zv impossible depuis $base. $($script:lastErr) Essais : $($script:probe -join ' | ')" }
    Write-Host "Installation de l'agent Zabbix 2 $v…"
    $msiArgs = "/i `"$msi`" /qn /norestart SERVER=$srv SERVERACTIVE=$srv HOSTNAME=$hostName"
    $proc = Start-Process msiexec.exe -Wait -PassThru -ArgumentList $msiArgs
    Remove-Item -Force $msi -ErrorAction SilentlyContinue
    if ($proc.ExitCode -ne 0 -and $proc.ExitCode -ne 3010) { throw "Installation de l'agent Zabbix : msiexec a répondu $($proc.ExitCode)" }
}

# Configuration (aussi à la relance : autre serveur, nom de la machine changé)
$conf = Join-Path ${env:ProgramFiles} 'Zabbix Agent 2\zabbix_agent2.conf'
if (-not (Test-Path $conf)) { throw "Fichier de configuration introuvable : $conf" }
$lines = Get-Content -Path $conf
foreach ($kv in @(@('Server', $srv), @('ServerActive', $srv), @('Hostname', $hostName))) {
    $k = $kv[0]; $val = $kv[1]
    if ($lines -match "^$k=") { $lines = $lines -replace "^$k=.*", "$k=$val" } else { $lines += "$k=$val" }
}
Set-Content -Path $conf -Value $lines -Encoding ASCII
# Pare-feu : l'installeur ajoute son exception ; on la garantit aussi en cas de relance
if (-not (Get-NetFirewallRule -DisplayName 'Zabbix Agent 2 (VM Factory)' -ErrorAction SilentlyContinue)) {
    New-NetFirewallRule -DisplayName 'Zabbix Agent 2 (VM Factory)' -Direction Inbound -Protocol TCP -LocalPort 10050 -Action Allow | Out-Null
}
Set-Service -Name $svcName -StartupType Automatic
Restart-Service -Name $svcName
Start-Sleep -Seconds 2
$svc = Get-Service -Name $svcName
if ($svc.Status -ne 'Running') { throw "Le service « $svcName » ne démarre pas (état : $($svc.Status))" }
Write-Host "Agent Zabbix actif (hôte $hostName, serveur $srv, port 10050)"
