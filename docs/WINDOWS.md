# Windows Server 2025 et Windows 11

## 1. Les ISO
Les ISO ne sont **pas téléchargées automatiquement** (licences, liens qui changent). Déposez-les dans `isos/` avec ces noms :

| Template | Fichier attendu | Source habituelle |
|---|---|---|
| `win-server-2025` | `isos/win-server-2025.iso` | Centre d'évaluation Microsoft (180 jours) ou votre accès éducation / licences en volume |
| `win-11` | `isos/win-11.iso` | Centre d'évaluation Microsoft (Entreprise, 90 jours) ou votre accès éducation / licences en volume |

Après dépôt, `vmfactory check` affiche l'ISO comme *présent*. Pour figer l'empreinte, copiez la somme SHA256 affichée au premier build dans `[iso] sha256 = "…"` du `template.toml`.

> **Licences et expiration** : les versions d'évaluation expirent. Pour un usage durable en cours, utilisez les licences éducation de votre établissement
> (renseignez la clé dans `product_key` de `[build]`). Vérifiez avec votre revendeur comment l'activation se comporte pour des VM clonées ; cela n'a pas pu être testé ici.

## 2. Choisir la bonne édition (`image_index`)
Un ISO Windows contient plusieurs éditions. Le numéro à mettre dans `image_index` :
```bash
sudo apt install wimtools p7zip-full
7z e isos/win-server-2025.iso sources/install.wim -o/tmp/wim && wiminfo /tmp/wim/install.wim | grep -E '^(Index|Name)'
```
(Sous Windows : `dism /Get-WimInfo /WimFile:D:\sources\install.wim`.) Pour Server 2025 : en général `2` = *Standard (Desktop Experience)*, `1` = Standard **Core** (sans bureau).
Pour l'ISO Entreprise de Windows 11 : `1`.

## 3. Ce que fait l'installation
1. QEMU démarre l'ISO avec un 2ᵉ CD contenant `autounattend.xml` (généré depuis `builders/windows/autounattend.xml.tpl`).
2. Windows s'installe sur un disque **SATA**, en **BIOS**, avec clavier AZERTY (interface en anglais, formats français). Pour Windows 11, les contrôles TPM/Secure Boot/RAM/CPU sont ignorés.
3. Au premier démarrage : réseau en « privé », WinRM activé (Packer s'y connecte), mot de passe sans expiration.
4. Packer copie l'agent `lab-init`, les outils invités (si présents), applique `cleanup.ps1`.
5. **sysprep /generalize** éteint la machine : chaque clone aura un identifiant (SID) et un nom propres.

Comptes par défaut : Windows Server → `Administrator` ; Windows 11 → `labo` (administrateur local). Mot de passe : celui de `template.toml`
(**évitez `& < >` dans ces mots de passe : ils sont écrits dans du XML**).

## 4. Outils invités (facultatif, recommandé)
Sans eux, Windows fonctionne mais avec un affichage basique (résolution limitée, pas de redimensionnement, souris à « libérer »).
1. VMware Tools : `https://packages.vmware.com/tools/releases/latest/windows/` → *VMware-tools-…-x86_64.exe* ou `windows.iso` ; extraire le contenu dans `tools/guest-tools/vmware/` (doit contenir `setup64.exe`).
2. VirtualBox : `VBoxGuestAdditions.iso` (dossier d'installation de VirtualBox) ; extraire dans `tools/guest-tools/vbox/` (doit contenir `VBoxWindowsAdditions.exe` et `cert/`).
3. Refaire `vmfactory build` du template Windows.

Au premier démarrage, l'agent lit le modèle de la machine (`VMware…` ou `VirtualBox`) et n'installe que les outils de l'hyperviseur présent.

## 5. Dépannage
| Symptôme | Piste |
|---|---|
| Le build reste bloqué à « Waiting for WinRM » | regarder l'écran en VNC : l'installation est-elle bloquée sur une question ? mauvais `image_index` ? carte réseau non reconnue ? |
| « Windows cannot find the Microsoft Software License Terms » | `image_index` incorrect, ou ISO différent de celui attendu |
| Windows 11 refuse l'installation | la clé `LabConfig` n'a pas été prise en compte : vérifier l'ordre des `RunSynchronous` dans `autounattend.xml.tpl` |
| Échec de sysprep | `C:\Windows\System32\Sysprep\Panther\setupact.log` ; cause fréquente : applications du Store mises à jour ; relancer le build |
| Écran bleu `INACCESSIBLE_BOOT_DEVICE` dans l'hyperviseur | le disque n'est pas attaché en SATA (le lanceur utilise toujours SATA) |
| Pas de réseau sous VirtualBox | pilote de la carte 82540EM absent : voir docs/RISKS.md §1.1 |
| La VM n'applique pas sa config | `C:\ProgramData\LabInit\lab-init.log` ; le CD `LABCFG` est-il visible dans l'Explorateur ? |
| `ad-ds` échoue | complexité du mot de passe (8 car., 3 types) ; voir le journal |
