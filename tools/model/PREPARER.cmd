@echo off
rem Preparation d'une VM Windows "modele" : installe l'agent LabInit, nettoie, puis lance sysprep (extinction a la fin).
net session >nul 2>&1
if %errorlevel% neq 0 (
  powershell -NoProfile -Command "Start-Process -Verb RunAs -FilePath '%~f0'"
  exit /b
)
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0prepare-model.ps1"
echo.
echo Si la machine ne s'eteint pas, une erreur s'est produite : lisez le message ci-dessus.
pause
