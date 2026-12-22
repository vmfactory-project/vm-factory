# install-agent.ps1 : exécuté PENDANT la fabrication du template Windows (par Packer).
# Installe l'agent lab-init et prépare la machine pour être clonée sur n'importe quel hyperviseur.
$ErrorActionPreference = 'Stop'

# --- Agent + tâche planifiée à chaque démarrage (SYSTEM)
$dst = 'C:\ProgramData\LabInit'
New-Item -ItemType Directory -Force -Path $dst | Out-Null
Copy-Item 'C:\Windows\Temp\lab-init.ps1' "$dst\lab-init.ps1" -Force
$action  = New-ScheduledTaskAction -Execute 'powershell.exe' -Argument "-NoProfile -ExecutionPolicy Bypass -File `"$dst\lab-init.ps1`""
$trigger = New-ScheduledTaskTrigger -AtStartup
$princ   = New-ScheduledTaskPrincipal -UserId 'SYSTEM' -LogonType ServiceAccount -RunLevel Highest
$set     = New-ScheduledTaskSettingsSet -ExecutionTimeLimit (New-TimeSpan -Hours 3) -StartWhenAvailable
Register-ScheduledTask -TaskName 'LabInit' -Action $action -Trigger $trigger -Principal $princ -Settings $set -Force | Out-Null

# --- Confort et compatibilité TP
# Horloge matérielle en heure locale (comportement Windows par défaut ; VirtualBox/VMware sont réglés en conséquence)
# Ping autorisé (réseaux de TP)
netsh advfirewall firewall add rule name="VM Factory ICMPv4 in" protocol=icmpv4:8,any dir=in action=allow | Out-Null
# Bureau à distance
Set-ItemProperty 'HKLM:\System\CurrentControlSet\Control\Terminal Server' -Name fDenyTSConnections -Value 0
Enable-NetFirewallRule -Group '@FirewallAPI.dll,-28752' -ErrorAction SilentlyContinue   # groupe "Bureau a distance", quelle que soit la langue
# Pas d'écran de verrouillage ni de mise en veille de l'écran dans une VM de TP
powercfg /change monitor-timeout-ac 0 | Out-Null
powercfg /change standby-timeout-ac 0 | Out-Null
# Pas de Ctrl+Alt+Suppr a l'ouverture de session (pratique dans une VM de TP)
Set-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System' -Name DisableCAD -Value 1 -Type DWord
# Pas de demande de "rapport d'arrêt" au redémarrage
New-Item 'HKLM:\SOFTWARE\Policies\Microsoft\Windows NT\Reliability' -Force | Out-Null
Set-ItemProperty 'HKLM:\SOFTWARE\Policies\Microsoft\Windows NT\Reliability' -Name ShutdownReasonOn -Value 0 -Type DWord

Write-Host 'Agent LabInit installé.'
