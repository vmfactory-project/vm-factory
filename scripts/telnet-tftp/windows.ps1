# Clients Telnet et TFTP : Windows Server (fonctionnalités de serveur) ou Windows 10/11 (fonctionnalités facultatives).
# Relançable sans risque : déjà activés, rien ne change.
$ErrorActionPreference = 'Stop'
$os = Get-CimInstance Win32_OperatingSystem
if ($os.ProductType -ne 1) {
    Install-WindowsFeature Telnet-Client, TFTP-Client | Out-Null
} else {
    foreach ($f in 'TelnetClient', 'TFTP') {
        Enable-WindowsOptionalFeature -Online -FeatureName $f -All -NoRestart | Out-Null
    }
}
foreach ($exe in 'telnet.exe', 'tftp.exe') {
    if (-not (Test-Path "$env:SystemRoot\System32\$exe")) { throw "$exe absent après l'installation" }
    Write-Host "$exe : présent"
}
