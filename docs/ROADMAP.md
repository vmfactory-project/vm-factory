# Évolutions prévues

## Version 2 en cours (cahier des charges : une VM à la fois)
* ✅ **Étape 1** : un « environnement » par hyperviseur (pfSense + VM individuelles), détection de pfSense et de ses interfaces,
  ajout d'une VM dans un réseau existant, état réel des VM, actions VM par VM, avertissement à la suppression de pfSense,
  thème clair/sombre, onglets « Toutes les VM » (tri) et « Groupes par réseau » (clic droit / « ⋯ »). Maquette validée : artefact « VM Factory v2 – maquette ».
* ✅ **Étape 2** (à valider sur vrai matériel) : « Ajouter plusieurs VM » (aperçu modifiable : modèle, nom, réseau, IP prévue, CPU, RAM, disque),
  fenêtre « Ressources » d'une VM existante (arrêt propre, modification, redémarrage), disque agrandi dès la création ou plus tard
  (jamais réduit). Images Debian : une seule partition + fichier d'échange ; l'agent étend la partition au démarrage (growpart).
  Compte de connexion des VM Linux au choix (défaut publié par le serveur, section [account] : labo/P@ssw0rd) ; l'agent renomme le compte du template. Windows : à reprendre par la partie Windows (champ login_user de lab.json).
  Images en cache sur le PC de l'élève : anciennes versions supprimées automatiquement, place occupée affichée, bouton « Vider ».
  Partage des images entre élèves (bouton « Ouvrir le dossier », liste des images, aide) et mode hors ligne
  (dernière copie du catalogue ; images vérifiées par SHA256 avant usage).
  Fonctionnalités selon le genre de machine (Windows 11 = client : jonction au domaine seulement) ;
  création ou démarrage refusés si l'espace disque ou la mémoire disponible ne suffisent pas
  (au lieu d'une VM « en pause », cas HostMemoryLow constaté avec Windows Server sur un PC de 6 Go).
  Reste à faire : redirection DNS dans pfSense pour un serveur DNS ajouté après pfSense (demande une reconfiguration de pfSense).
* ✅ **Convergence C1 (partie Windows de Julien)** : images Windows Server 2025 et Windows 11 (fabriquées à la main + sysprep),
  suivi de la configuration Windows par le port série et fenêtre ouverte à la fin (adapté à la v2).
* ⏳ **Environnement de test sur Proxmox** : serveur + PC d'élèves simulés (docs/PROXMOX.md, tools/proxmox/create-test-env.sh).
* ✅ Projet renommé **VM Factory** (`vmfactory.labo.internal`, préfixe `vmf-`) ; serveur Apache avec le certificat de l'établissement (docs/SERVEUR-APACHE.md).
* ✅ Interface en **français / anglais** (bouton FR/EN, textes `*_en` des modèles et fonctionnalités), thème et langue mémorisés
  entre deux lancements (`prefs.json` dans le dossier de données) ; VM renommées dans l'hyperviseur : nouveau nom en titre,
  « Initialement : … » dessous. Compte par défaut de toutes les VM (sauf pfSense) : **labo / P@ssw0rd** (Windows : compte ajouté
  par la fonctionnalité automatique `default-account`).
* ✅ (à valider sur vrai pfSense) **Modifications de pfSense après sa création** : agent v2 (`agents/freebsd/labinit.sh`), scripts PHP générés
  par le lanceur, réponse par le port série. Première : relais DHCP. Suivantes possibles sans nouvelle image : redirection DNS
  vers un serveur ajouté après pfSense, redirections de ports, règles, DMZ stricte, serveur DHCP de pfSense, mot de passe admin.
* Version de pfSense : image 2.7.2 ; passage à 2.9.0 à tester (installeur, config.xml, relais) — voir docs/PFSENSE.md.
* ⏳ **Étape 3** : fenêtre d'application dédiée, installeur, mise à jour automatique.


## Prévu (après l'intégration de la partie Windows)
1. **État enregistré par VM**, le laboratoire devenant un simple regroupement facultatif : VM individuelles, suppression d'une seule VM.
2. **Ajouter des VM à un laboratoire existant.** Limite : modifier la configuration de pfSense (redirection DNS, réseaux) passe par un nouveau CD de configuration et un redémarrage, ce qui **efface les réglages faits à la main** dans pfSense → avertissement et confirmation obligatoires.
3. **Vue en temps réel des VM de l'hyperviseur.** VirtualBox : liste complète. VMware : seulement les VM en cours d'exécution et celles créées par VM Factory. On ne gère que les VM de VM Factory ; les autres sont affichées en lecture seule.
4. **Lanceur sous forme d'application** (fenêtre dédiée, installeur, mise à jour automatique). Prévoir la signature du programme (avertissement SmartScreen) ou un déploiement par GPO.

## Version finale (petites précautions)
* Packer : borner la version du plugin QEMU (`version = "~> 1.1"` au lieu de `">= 1.1.0"` dans `builders/*/build.pkr.hcl`,
  avec l'accord de Julien pour `builders/windows`), pour qu'une future 2.0 ne casse pas un build sans prévenir.

## Peut-être
* **virt-manager (libvirt/KVM)**, pour les étudiants sous Linux. Faisable : même matériel virtuel que la fabrication des images, un nouveau pilote dans `launcher/internal/hv/`.
  Points d'attention : mode « système » de libvirt (étudiant dans le groupe `libvirt`) pour les réseaux privés, droits d'accès aux disques (AppArmor, dossier personnel fermé), réseau NAT `default` actif.
* **Hyper-V** : plus délicat (droits administrateur, disques VHDX, cartes réseau de pfSense nommées `hn0` au lieu de `em0`).
