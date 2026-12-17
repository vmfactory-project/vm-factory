param($Lab, $Params)
# Compte de connexion choisi dans le lanceur (lab.json : login_user, admin_password), administrateur local.
# Le compte d'origine du modèle (student / Administrateur) reçoit le même mot de passe (fait par l'agent).
# Exécutée en premier (avant Active Directory) : sur un contrôleur de domaine, le compte devient un compte du domaine.
$ErrorActionPreference = 'Stop'
$name = [string]$Lab.login_user
$pass = [string]$Lab.admin_password
# Compte vide = même nom que le compte du modèle (ex. labo sur Windows 11) : rien à créer, mais la suite (bouton
# d'alimentation, extension de C:) doit quand même être faite.
if (-not $name) { Write-Host 'Aucun compte supplémentaire demandé.' } else {
$sec = ConvertTo-SecureString $pass -AsPlainText -Force
$u = Get-LocalUser -Name $name -ErrorAction SilentlyContinue
if ($u) { $u | Set-LocalUser -Password $sec -PasswordNeverExpires $true; Write-Host "Compte $name : mot de passe mis à jour" }
else { New-LocalUser -Name $name -Password $sec -FullName $name -PasswordNeverExpires -AccountNeverExpires | Out-Null; Write-Host "Compte $name créé" }
# Groupe des administrateurs, par son identifiant (nom traduit selon la langue de Windows)
$admins = (Get-LocalGroup -SID 'S-1-5-32-544').Name
if (-not (Get-LocalGroupMember -Group $admins -Member $name -ErrorAction SilentlyContinue)) { Add-LocalGroupMember -Group $admins -Member $name }
Write-Host "$name ajouté au groupe $admins"
}

# Compte Administrateur intégré : la partie « Ajouter des logiciels » du lanceur l'utilise pour installer des logiciels
# par les outils invités (c'est le seul compte dont les commandes ainsi lancées ont les droits complets : les autres
# administrateurs sont bridés par le contrôle de compte d'utilisateur). Windows 11 le livre désactivé : on l'active avec
# le mot de passe du lanceur et on le cache de l'écran de connexion. Rien à faire s'il est déjà actif (Windows Server).
$builtin = Get-LocalUser | Where-Object { $_.SID.Value -like 'S-1-5-21-*-500' } | Select-Object -First 1
if ($builtin -and -not $builtin.Enabled -and $pass) {
    $builtin | Set-LocalUser -Password (ConvertTo-SecureString $pass -AsPlainText -Force) -PasswordNeverExpires $true
    $builtin | Enable-LocalUser
    $ul = 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon\SpecialAccounts\UserList'
    New-Item -Path $ul -Force | Out-Null
    New-ItemProperty -Path $ul -Name $builtin.Name -Value 0 -PropertyType DWord -Force | Out-Null
    Write-Host "Compte $($builtin.Name) activé (caché de l'écran de connexion) pour l'ajout de logiciels"
}

# Bouton d'alimentation (« Arrêter » dans VirtualBox ou dans le lanceur) = arrêt de Windows, session ouverte ou non
powercfg /setacvalueindex SCHEME_CURRENT SUB_BUTTONS PBUTTONACTION 3 | Out-Null
powercfg /setactive SCHEME_CURRENT | Out-Null
Set-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System' -Name shutdownwithoutlogon -Value 1 -Type DWord
Write-Host "Bouton d'alimentation : arrêt"

# Disque agrandi dans le lanceur (Ressources) : Windows ne l'utilise pas tout seul (espace « non alloué »).
# Une tâche planifiée étend C: au maximum à chaque démarrage (sans effet si le disque n'a pas grandi).
# Limite : une partition placée après C: (récupération) empêche l'extension ; le journal le dit.
$ext = 'C:\ProgramData\LabInit\extend-c.ps1'
Set-Content -Path $ext -Encoding UTF8 -Value @'
$log = 'C:\ProgramData\LabInit\extend-c.log'
function L($m) { "$(Get-Date -Format s)  $m" | Add-Content -Path $log -Encoding UTF8 }
try {
    'rescan' | diskpart | Out-Null          # relit la taille du disque
    Start-Sleep -Seconds 5
    $p = Get-Partition -DriveLetter C
    $max = (Get-PartitionSupportedSize -DriveLetter C).SizeMax
    if ($max - $p.Size -gt 512MB) {
        Resize-Partition -DriveLetter C -Size $max
        L ("C: agrandi : {0:N1} Go -> {1:N1} Go" -f ($p.Size / 1GB), ($max / 1GB))
    } else {
        $disk = Get-Disk -Number $p.DiskNumber
        $free = $disk.Size - $disk.AllocatedSize
        if ($free -gt 1GB) {
            $after = Get-Partition -DiskNumber $p.DiskNumber | Where-Object { $_.Offset -gt $p.Offset }
            L ("{0:N1} Go non alloués, mais C: ne peut pas s'étendre (partition après C: : {1})" -f ($free / 1GB), (($after | ForEach-Object { "$($_.PartitionNumber) $($_.Type) $([math]::Round($_.Size/1MB)) Mo" }) -join ', '))
        }
    }
} catch { L "échec : $_" }
'@
$act  = New-ScheduledTaskAction -Execute 'powershell.exe' -Argument "-NoProfile -ExecutionPolicy Bypass -File `"$ext`""
$trig = New-ScheduledTaskTrigger -AtStartup
$prin = New-ScheduledTaskPrincipal -UserId 'SYSTEM' -LogonType ServiceAccount -RunLevel Highest
Register-ScheduledTask -TaskName 'VMFactory-ExtendC' -Action $act -Trigger $trig -Principal $prin -Force | Out-Null
Write-Host 'Extension automatique de C: au démarrage : tâche VMFactory-ExtendC créée'
exit 0
