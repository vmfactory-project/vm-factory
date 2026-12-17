# Outils d'administration par Chocolatey (installé s'il est absent). Relancé : outils mis à jour.
# PuTTY : paquet « putty.install » (installeur officiel, raccourci dans le menu Démarrer) ; « putty » seul installe la
# version portable dans C:\ProgramData\chocolatey, introuvable par la recherche de Windows.
# Npcap (capture de Wireshark) n'est pas installé : sa version gratuite interdit l'installation silencieuse.
$ErrorActionPreference = 'Stop'
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
$choco = Join-Path $env:ProgramData 'chocolatey\bin\choco.exe'
if (-not (Test-Path $choco)) {
    Write-Host "Installation de Chocolatey…"
    Set-ExecutionPolicy Bypass -Scope Process -Force
    Invoke-Expression ((New-Object System.Net.WebClient).DownloadString('https://community.chocolatey.org/install.ps1'))
}
if (-not (Test-Path $choco)) { throw "Chocolatey n'a pas pu être installé (accès Internet ?)" }
& $choco upgrade -y --no-progress putty.install winscp notepadplusplus 7zip wireshark
if ($LASTEXITCODE -notin 0, 1641, 3010) { throw "Chocolatey a répondu $LASTEXITCODE" }
Write-Host "Outils installés ou à jour"
