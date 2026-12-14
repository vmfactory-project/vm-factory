Outils invités Windows (FACULTATIF mais recommandé : résolution d'écran, souris intégrée, presse-papiers).

Déposez ici le contenu des CD d'outils invités des deux hyperviseurs :

  vmware/   <- contenu du CD « VMware Tools » pour Windows (windows.iso), doit contenir setup64.exe
  vbox/     <- contenu de VBoxGuestAdditions.iso, doit contenir VBoxWindowsAdditions.exe et le dossier cert/

Ils seront copiés dans C:\LabTools de chaque template Windows ; au premier démarrage, l'agent lab-init
détecte l'hyperviseur et n'installe que les outils correspondants. Voir docs/WINDOWS.md.
