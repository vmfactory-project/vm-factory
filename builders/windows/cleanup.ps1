# Dernière étape avant sysprep : allège l'image et évite les causes classiques d'échec de sysprep sur Windows 11.
$ErrorActionPreference = 'Continue'

# Pas de mises à jour automatiques des applications du Store ni de "suggestions" : elles font échouer sysprep.
if (-not (Test-Path 'HKLM:\SOFTWARE\Policies\Microsoft\WindowsStore')) { New-Item 'HKLM:\SOFTWARE\Policies\Microsoft\WindowsStore' -Force | Out-Null }
Set-ItemProperty 'HKLM:\SOFTWARE\Policies\Microsoft\WindowsStore' -Name AutoDownload -Value 2 -Type DWord
if (-not (Test-Path 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\CloudContent')) { New-Item 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\CloudContent' -Force | Out-Null }
Set-ItemProperty 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\CloudContent' -Name DisableWindowsConsumerFeatures -Value 1 -Type DWord

# Sysprep ne doit pas consommer de "rearmement" de licence (limite du nombre de generalisations d'une meme installation)
if (-not (Test-Path 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\SoftwareProtectionPlatform')) { New-Item 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\SoftwareProtectionPlatform' -Force | Out-Null }
Set-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\SoftwareProtectionPlatform' -Name SkipRearm -Value 1 -Type DWord

# Pas de chiffrement automatique du disque (chiffrement de l'appareil / BitLocker de Windows 11 24H2) : il empeche sysprep
if (-not (Test-Path 'HKLM:\SYSTEM\CurrentControlSet\Control\BitLocker')) { New-Item 'HKLM:\SYSTEM\CurrentControlSet\Control\BitLocker' -Force | Out-Null }
Set-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Control\BitLocker' -Name PreventDeviceEncryption -Value 1 -Type DWord

# Stockage reserve de Windows 11 : sysprep refuse de demarrer s'il est utilise (erreur 0x975)
& dism.exe /Online /Set-ReservedStorageState /State:Disabled | Out-Null
reg.exe add "HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\ReserveManager" /v ShippedWithReserves /t REG_DWORD /d 0 /f | Out-Null
reg.exe add "HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\ReserveManager" /v MiscPolicyInfo /t REG_DWORD /d 2 /f | Out-Null

# Les services de mise à jour ne doivent pas travailler pendant sysprep
# Pas de mises a jour automatiques pendant la preparation (evite les redemarrages surprise)
if (-not (Test-Path 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate\AU')) { New-Item 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate\AU' -Force | Out-Null }
Set-ItemProperty 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate\AU' -Name NoAutoUpdate -Value 1 -Type DWord
# Arret du service : on attend 1 minute au maximum, puis on arrete le processus de force
& sc.exe stop wuauserv | Out-Null
for ($i = 0; $i -lt 12; $i++) { if ((Get-Service wuauserv).Status -eq 'Stopped') { break }; Start-Sleep -Seconds 5 }
if ((Get-Service wuauserv).Status -ne 'Stopped') {
    $wuPid = (Get-CimInstance Win32_Service -Filter "Name='wuauserv'").ProcessId
    if ($wuPid) { Stop-Process -Id $wuPid -Force -ErrorAction SilentlyContinue }
}
Set-Service wuauserv -StartupType Manual -ErrorAction SilentlyContinue

# Nettoyage du magasin de composants : DÉSACTIVÉ. Suspect n°1 dans la disparition de
# C:\Windows\System32\Sysprep\sysprep.exe et l'échec de sfc (TrustedInstaller) constatés au build du 23/10/2026.
# Dism.exe /online /Cleanup-Image /StartComponentCleanup /ResetBase | Out-Null
Remove-Item -Recurse -Force "$env:TEMP\*" -ErrorAction SilentlyContinue
Get-EventLog -List | ForEach-Object { Clear-EventLog -LogName $_.Log -ErrorAction SilentlyContinue }
Write-Host 'Nettoyage terminé.'
