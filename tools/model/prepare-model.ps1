# prepare-model.ps1 : prepare une VM Windows "modele" installee a la main, puis la generalise (sysprep).
# A lancer depuis le CD d'outils (PREPARER.cmd). La VM s'eteint a la fin : NE PAS la redemarrer, exporter son disque.
param([string]$Password = 'P@ssw0rd')
$ErrorActionPreference = 'Stop'
$here = Split-Path -Parent $MyInvocation.MyCommand.Path
Start-Transcript -Path 'C:\Windows\Temp\prepare-model.log' -Force | Out-Null

Write-Host '1/5 Copie des fichiers'
Copy-Item (Join-Path $here 'lab-init.ps1') 'C:\Windows\Temp\lab-init.ps1' -Force
$xml = (Get-Content (Join-Path $here 'sysprep-unattend.xml.tpl') -Raw -Encoding UTF8).Replace('${password}', $Password)
[IO.File]::WriteAllText('C:\Windows\Temp\sysprep-unattend.xml', $xml, (New-Object Text.UTF8Encoding($true)))

Write-Host '2/5 Installation de l''agent LabInit'
& powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $here 'install-agent.ps1')
if ($LASTEXITCODE -ne 0) { throw 'install-agent.ps1 a echoue' }

Write-Host '3/5 Nettoyage'
& powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $here 'cleanup.ps1')

Write-Host '4/5 Verifications'
$sysprep = 'C:\Windows\System32\Sysprep\sysprep.exe'
if (-not (Test-Path $sysprep)) { throw "sysprep.exe est absent : $sysprep" }
if (-not (Get-ScheduledTask -TaskName 'LabInit' -ErrorAction SilentlyContinue)) { throw 'la tache LabInit n''existe pas' }
if (-not (Test-Path 'C:\ProgramData\LabInit\lab-init.ps1')) { throw 'lab-init.ps1 absent' }
if (-not (Select-String -Path 'C:\ProgramData\LabInit\lab-init.ps1' -Pattern 'code 2' -Quiet)) { throw 'lab-init.ps1 n''est pas la version a jour (code 2 absent) : refaire le CD d''outils' }
# C: doit etre la derniere partition : sinon le lanceur ne pourra pas agrandir le disque (tache VMFactory-ExtendC)
$c = Get-Partition -DriveLetter C
$after = @(Get-Partition -DiskNumber $c.DiskNumber | Where-Object { $_.Offset -gt $c.Offset })
if ($after.Count) {
    throw ("une partition se trouve apres C: (" + (($after | ForEach-Object { "n$($_.PartitionNumber) $($_.Type)" }) -join ', ') + ") : voir IMAGES-FINALES.md, etape 3 (reagentc /disable, suppression de la partition Recovery, extend, reagentc /enable)")
}

Write-Host '5/5 Sysprep : la machine va s''eteindre. NE PAS la redemarrer ensuite.'
Stop-Transcript | Out-Null
Start-Process $sysprep -ArgumentList '/generalize','/oobe','/shutdown','/unattend:C:\Windows\Temp\sysprep-unattend.xml' -Wait
