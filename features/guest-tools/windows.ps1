param($Lab, $Params)
# Outils invités : installés depuis le CD que le lanceur attache à la VM (ISO fournie par VirtualBox ou VMware).
# Se termine par « exit 3010 » après une installation (l'agent redémarre la VM), sauf si une fonctionnalité suivante redémarre.
$ErrorActionPreference = 'Stop'
$model = (Get-CimInstance Win32_ComputerSystem).Model

if ($model -match 'VirtualBox' -and (Get-Service VBoxService -ErrorAction SilentlyContinue)) { Write-Host 'Guest Additions déjà installées.'; exit 0 }
if ($model -match 'VMware' -and (Get-Service VMTools -ErrorAction SilentlyContinue)) { Write-Host 'VMware Tools déjà installés.'; exit 0 }

# Redémarrage : inutile tout de suite si une fonctionnalité suivante redémarre de toute façon la VM
# (jonction au domaine, Active Directory) : un redémarrage de moins (1 à 3 minutes sous Windows 11).
$ids = @($Lab.features | Where-Object { $_ } | ForEach-Object { [string]$_.id })
$after = $ids | Select-Object -Skip ([array]::IndexOf($ids, 'guest-tools') + 1)
$rebootLater = [bool]($after | Where-Object { $_ -in @('ad-join', 'ad-ds') })
function Finish { if ($rebootLater) { Write-Host 'Redémarrage reporté : il sera fait à la fin de la fonctionnalité suivante.'; exit 0 } else { exit 3010 } }

# Chercher le CD des outils parmi les lecteurs (le CD LABCFG ne les contient pas)
$cds = Get-Volume -ErrorAction SilentlyContinue | Where-Object { $_.DriveType -eq 'CD-ROM' -and $_.DriveLetter } | ForEach-Object { '{0}:\' -f $_.DriveLetter }
foreach ($d in $cds) {
    $vbox = Join-Path $d 'VBoxWindowsAdditions.exe'
    $vmw  = Join-Path $d 'setup64.exe'
    if ($model -match 'VirtualBox' -and (Test-Path $vbox)) {
        Write-Host "Guest Additions VirtualBox depuis $d"
        # Certificats d'Oracle approuvés d'abord : sinon Windows demande confirmation pour les pilotes
        $certutil = Join-Path $d 'cert\VBoxCertUtil.exe'
        if (Test-Path $certutil) {
            Get-ChildItem (Join-Path $d 'cert') -Filter 'vbox*.cer' | ForEach-Object {
                & $certutil add-trusted-publisher $_.FullName --root $_.FullName | Out-Null
            }
        }
        $p = Start-Process $vbox -ArgumentList '/S' -Wait -PassThru
        Write-Host "Code de sortie : $($p.ExitCode)"
        Finish
    }
    if ($model -match 'VMware' -and (Test-Path $vmw)) {
        Write-Host "VMware Tools depuis $d"
        $p = Start-Process $vmw -ArgumentList '/S /v "/qn REBOOT=R"' -Wait -PassThru
        Write-Host "Code de sortie : $($p.ExitCode)"
        Finish
    }
}
Write-Host "Aucun CD d'outils invités pour $model (ISO absente sur le PC hôte) : rien à faire."
exit 0
