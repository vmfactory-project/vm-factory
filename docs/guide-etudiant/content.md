## À lire d'abord

VM Factory est un programme qui crée pour vous, en quelques clics, un **laboratoire de machines virtuelles** (VM) sur votre propre ordinateur : un pare-feu pfSense, des serveurs Windows ou Debian, des postes clients. Les machines arrivent déjà installées et se configurent seules.

Ce guide vous accompagne de la connexion au réseau de l'établissement jusqu'à votre premier laboratoire qui fonctionne. Il marche sous **Windows 10 ou 11** et sous **Linux**, avec **VirtualBox 7** ou **VMware Workstation**.

| Étape | Ce que vous faites |
| --- | --- |
| 1 | Vous vous connectez au réseau de l'établissement |
| 2 | Vous téléchargez le lanceur sur `https://vmfactory.labo.internal` |
| 3 | Vous lancez le lanceur : une page s'ouvre dans votre navigateur |
| 4 | Vous choisissez vos machines et vous cliquez sur « Créer » |
| 5 | Vous attendez que les machines se configurent, puis vous vous connectez |
| 6 | Si besoin, vous installez des logiciels dans vos machines (GLPI, Nginx…) |

## Avant de commencer

| Il vous faut | Détail |
| --- | --- |
| Un seul hyperviseur | **VirtualBox 7** ou **VMware Workstation** (gratuit). N'installez pas les deux : le lanceur utilise celui qu'il détecte |
| De la mémoire | Environ **10 Go de mémoire (RAM) libres** pour un laboratoire complet. Fermez les applications lourdes. Avec moins de mémoire, tout fonctionne mais la configuration des machines peut être **3 à 4 fois plus longue** (voir l'étape 6) |
| De la place sur le disque | Entre **60 et 90 Go** pour un laboratoire complet |
| Le réseau de l'établissement | Pour le premier téléchargement des images (voir l'étape 1) |
| Un navigateur | Firefox, Chrome, Edge… : l'interface du lanceur s'y affiche |

> **Windows et VirtualBox.** Si Hyper-V, WSL2 ou « Intégrité de la mémoire » sont activés sous Windows, VirtualBox fonctionne mais devient très lent. Dans ce cas, utilisez VMware Workstation.

## Étape 1 : se connecter au réseau de l'établissement

Le serveur VM Factory n'est visible que depuis le réseau de l'établissement. Choisissez **une** des deux solutions :

- **À distance : le VPN de l'établissement** (VPN = réseau privé virtuel, une connexion sécurisée vers le réseau de l'établissement). Ouvrez votre logiciel VPN et connectez-vous avec vos identifiants de l'établissement.
- **Sur place : le câble réseau.** Branchez votre ordinateur sur une prise du réseau qui donne accès au serveur (votre enseignant vous l'indique).

**Vérifier que la connexion fonctionne :** ouvrez votre navigateur et tapez l'adresse ci-dessous. La page d'accueil de VM Factory doit s'afficher.

```
https://vmfactory.labo.internal
```

> Un avertissement de sécurité peut apparaître : le site utilise le certificat de l'établissement. Vous pouvez continuer. Pour ne plus le voir, installez le certificat de l'établissement (voir « Option : installer le certificat de l'établissement », plus bas).

## Étape 2 : télécharger le lanceur

1. Sur la page d'accueil, repérez le bloc **« 1. Téléchargez le lanceur »**.
2. Cliquez sur le bouton de votre système : **Windows 10 / 11** ou **Linux**.
3. Attendez la fin du téléchargement. Le fichier se trouve dans votre dossier Téléchargements.

La page affiche aussi la liste des **modèles disponibles** (pfSense, Windows Server, Windows 11, Debian) avec leur version et leur taille : c'est ce que le lanceur téléchargera pour vous.

## Étape 3 : lancer le lanceur

**Sous Windows**

1. Double-cliquez sur le fichier téléchargé (`vmfactory-windows-amd64.exe`).
2. Si Windows affiche « SmartScreen a protégé votre PC » : cliquez sur **Informations complémentaires**, puis sur **Exécuter quand même**. Le programme est fourni par votre établissement.
3. Une fenêtre noire apparaît puis se cache toute seule : c'est normal. L'interface s'ouvre dans votre navigateur.

> **Mise à jour du lanceur sous Windows.** Si un ancien lanceur est encore ouvert, votre navigateur enregistre le nouveau sous un autre nom (par exemple `vmfactory-windows-amd64 (1).exe`). Lancez ce nouveau fichier : il arrête l'ancien lanceur et prend sa place. Vous pouvez ensuite supprimer l'ancien fichier.

**Sous Linux**

1. Ouvrez un terminal dans le dossier Téléchargements.
2. Rendez le fichier exécutable, puis lancez-le :

```
chmod +x vmfactory-linux-amd64
./vmfactory-linux-amd64
```

3. Votre navigateur s'ouvre sur la page du lanceur.

> **Bon à savoir.** L'adresse de la page du lanceur ressemble à `http://127.0.0.1:` suivi d'un numéro : c'est normal, c'est la liaison entre votre navigateur et le programme sur votre ordinateur.
>
> **Fermeture automatique.** Quand vous fermez l'onglet ou le navigateur, le lanceur s'arrête tout seul au bout de 15 secondes (3 minutes si le navigateur s'est fermé brutalement). Il ne s'arrête jamais pendant la création d'une VM, l'installation d'un logiciel ou la configuration d'une VM Windows. Actualiser la page (touche F5) ne l'arrête pas. Pour l'arrêter tout de suite, utilisez le bouton d'arrêt en haut à droite de la page. Pour revenir, relancez le programme : il rouvre la page.

### Quand une nouvelle version du lanceur est disponible

Si l'enseignant publie un lanceur plus récent, un **bandeau orange** s'affiche en haut de la page, avec un lien vers le site de l'établissement. Cliquez sur le lien, téléchargez le nouveau lanceur comme à l'étape 2 (il n'est pas utile d'actualiser la page du site), puis lancez-le : il remplace l'ancien. Vos machines et vos images ne sont pas touchées.

## Étape 4 : découvrir la page du lanceur

La page est découpée en quatre parties numérotées :

| Partie | Rôle |
| --- | --- |
| **1. Mon environnement** | Affiche l'hyperviseur détecté (VirtualBox ou VMware), l'état du pare-feu pfSense, la mémoire et l'espace disque, et les images déjà téléchargées sur votre PC |
| **2. Ajouter des VM** | Vous créez vos machines, soit une seule (onglet **Une VM**), soit plusieurs d'un coup (onglet **Plusieurs VM**) |
| **3. Mes VMs** | La liste de vos machines, avec leur état en temps réel (**Toutes les VM** ou **Groupes par réseau**) |
| **4. Ajouter des logiciels** | Vous installez un logiciel dans une machine déjà créée (étape 7) |

![Parties 1 et 2 de la page du lanceur](ecran-1.png)

En haut de la page, le point vert à côté de « Serveur » indique que le serveur de l'établissement répond. En haut à droite, vous pouvez changer la langue (EN / FR), passer en mode clair ou sombre, et arrêter VM Factory avec le bouton d'arrêt.

Si la partie 1 indique « Aucun hyperviseur détecté », installez VirtualBox 7 ou VMware Workstation, puis relancez le lanceur.

> **Avec VMware Workstation.** Avant l'installation de pfSense, un encadré orange vous demande de **fermer** VMware Workstation : les réseaux (segments LAN) sont déclarés dans ses préférences au moment où il se ferme. Une fois pfSense installé, l'encadré ne revient que si de nouveaux segments attendent : les VM sont déjà reliées, seuls leurs noms (lan_server…) apparaîtront dans Workstation après sa fermeture. Les VM que vous supprimez restent dans la liste de VMware Workstation jusqu'à sa fermeture, puis disparaissent d'elles-mêmes.

## Étape 5 : créer votre laboratoire

Rien n'est créé tant que vous n'avez pas cliqué sur **Créer**. Vous pouvez modifier chaque ligne avant.

### A. Le pare-feu pfSense (facultatif, recommandé)

pfSense est le routeur et le pare-feu de votre laboratoire : il relie vos machines entre elles et à Internet. Il apporte trois réseaux internes : **lan_client**, **lan_server** et **lan_dmz**. Sans lui, vos machines sont seulement en NAT (accès direct à Internet) ou en Bridge (sur le réseau de l'établissement).

- **Cas simple :** ne faites rien. Si votre liste de machines contient pfSense (c'est le cas du laboratoire type), il est installé avec le plan d'adressage par défaut.
- **Cas personnalisé :** dans la partie « 1. Mon environnement », utilisez le bouton **Installer pfSense** pour choisir vous-même les réseaux et le mot de passe du compte `admin`. Dans l'onglet **Adressage**, la colonne **Installer** permet de décocher **lan_client** et **lan_dmz** : pfSense a alors une carte réseau de moins. Le premier réseau (**lan_server**, celui de l'interface web de pfSense) est toujours installé.

Il se configure seul au premier démarrage, puis redémarre une fois (environ 2 minutes). Un seul pfSense est possible par environnement. Une fois installé, la partie 1 affiche « pfsense détecté » avec ses réseaux, et les boutons **Serveur DHCP…** et **Relais DHCP…** permettent de choisir comment les machines reçoivent leur adresse.

### B. Créer plusieurs machines d'un coup (laboratoire type)

1. Dans « 2. Ajouter des VM », ouvrez l'onglet **Plusieurs VM**.
2. Dans la liste **Partir de**, choisissez **Labo type : pfSense + serveur + poste + Debian** (ou **Liste vide** pour composer vous-même).
3. Pour chaque ligne, vérifiez ou modifiez : le **modèle**, le **nom** de la machine, le **réseau** et l'adresse, les ressources (processeurs, mémoire, disque).
4. Ajoutez ou retirez des machines avec **+ Ajouter une ligne** et **Retirer**.
5. Si une ligne est incorrecte, le message **À corriger avant de créer** vous l'indique.
6. Cliquez sur **Créer**.

### C. Créer une seule machine

1. Ouvrez l'onglet **Une VM**.
2. Choisissez le **modèle** (par exemple Windows Server 2025) et donnez un **nom** à la machine.
3. Choisissez le **réseau de la VM** et l'adresse IP.
4. Si besoin, saisissez l'**utilisateur** et le **mot de passe** de la machine. Laissés vides, ils prennent les valeurs par défaut indiquées dans le libellé du champ.
5. Réglez si besoin les processeurs, la mémoire (RAM) et le disque (bouton **Modifier CPU / RAM / disque**).
6. Ouvrez la ligne **Fonctionnalités à installer** (bouton **Choisir**) et cochez les fonctionnalités voulues (voir le tableau ci-dessous). Une fonctionnalité incompatible avec une autre déjà cochée est grisée (par exemple, Active Directory grise Joindre un domaine et Serveur DNS).
7. Cliquez sur **Créer la VM**.

**Règles à respecter**

- Le nom fait **15 caractères au maximum** : lettres, chiffres et tirets. Il doit être unique.
- Dans l'onglet **Plusieurs VM**, le nom proposé suit le modèle choisi (`debiancli1`, `debiangui1`, `winserver1`, `pfsense`…) tant que vous ne l'avez pas modifié, et chaque nouvelle ligne reçoit le numéro suivant (debiancli2, debiancli3…).
- **Réseau :** NAT (accès Internet direct), Bridge (réseau de l'établissement) ou l'un des réseaux de pfSense. Le premier réseau de la liste est celui depuis lequel s'ouvre l'interface web de pfSense.
- **Adresse IP :** laissez vide pour que le lanceur choisisse, ou indiquez le dernier nombre de l'adresse. Le lanceur attribue les adresses fixes à partir de **.10**. Les fonctionnalités demandent un réseau pfSense, donc une adresse fixe.
- **IP dynamique :** la case **IP dynamique** (adresse donnée automatiquement) ne peut être cochée que s'il existe un serveur DHCP sur le réseau choisi : serveur DHCP ou relais DHCP de pfSense, ou une VM créée avec la fonctionnalité **Serveur DHCP**. Sinon elle est grisée, avec une explication.

**Les fonctionnalités**

| Fonctionnalité | Ce qu'elle fait |
| --- | --- |
| Serveur DHCP | Distribue des adresses IP sur un réseau (DHCP = attribution automatique d'adresses) |
| Serveur DNS | Résout les noms d'une zone ; pfSense redirige cette zone vers lui, donc tout le laboratoire la résout (DNS = annuaire des noms) |
| Active Directory, nouveau domaine | Crée un domaine avec contrôleur de domaine et DNS. La VM redémarre toute seule |
| Joindre un domaine Active Directory | Inscrit un poste dans le domaine d'un contrôleur existant (attend jusqu'à 15 minutes que le contrôleur soit prêt) ; champs Compte utilisateur du domaine (par défaut Administrateur) et Mot de passe de l'utilisateur |
| Serveur web | IIS (Windows Server uniquement) avec une page d'accueil indiquant le nom et l'adresse de la machine. Sous Debian, installez Nginx ou Apache depuis la partie 4 (étape 7) |
| DMZ isolée | La DMZ ne peut pas ouvrir de connexion vers les autres réseaux (elle garde Internet) |
| Compte de connexion | Ajouté d'office : crée le compte de connexion choisi (champs Utilisateur et Mot de passe) |
| Outils invités | Ajoutés d'office aux machines Windows : copier-coller, taille d'écran automatique, arrêt propre |

> **Active Directory :** le mot de passe doit être **complexe** (8 caractères au minimum, avec majuscule, minuscule et chiffre ou symbole). Créez d'abord le contrôleur de domaine, puis les postes qui le rejoignent (indiquez le même nom de domaine et l'adresse IP du contrôleur).
>
> **Nom de la machine et nom du domaine :** ils doivent être différents. Le nom NetBIOS du domaine est la première partie du nom de domaine (`domaineA.local` donne `DOMAINEA`) : une VM appelée `DomaineA` ne peut donc pas créer ce domaine, et le lanceur refuse la création en l'expliquant. Choisissez par exemple `srv-dc` pour la machine, ou remplissez le champ **Nom NetBIOS**. Les majuscules du nom de domaine n'ont pas d'importance.

### D. Le premier téléchargement

Au premier lancement, le lanceur télécharge les images nécessaires : des barres de progression s'affichent. Ce téléchargement est **long mais n'a lieu qu'une fois par modèle** ; les images restent sur votre PC. Si le téléchargement s'interrompt, relancez la création : il reprend là où il s'est arrêté.

**Changer d'avis pendant le téléchargement.** Le bouton **Annuler le téléchargement**, sous les barres de progression, arrête le téléchargement en une ou deux secondes et efface la partie déjà reçue. Aucune machine n'est créée ni modifiée : les images sont toujours téléchargées avant toute création. Une fois les images téléchargées, le bouton disparaît et la création va jusqu'au bout. Le lanceur vérifie l'intégrité de chaque image (empreinte SHA256) avant de l'utiliser. Quand l'enseignant publie une nouvelle version d'une image, le lanceur utilise par défaut la version déjà présente sur votre PC : une case permet de télécharger la nouvelle version à la place. Si vous changez de langue ou actualisez la page pendant une création, la progression réapparaît : la création continue.

## Étape 6 : attendre la configuration

Dès que la création est terminée, les machines démarrent et **se configurent seules** : nom, adresse IP, comptes, fonctionnalités.

- Comptez **1 à 5 minutes**, plus pour Windows.
- Sur un PC qui a peu de mémoire (8 Go par exemple), comptez **3 à 4 fois plus**. Pour aller plus vite : ne configurez qu'**une machine Windows à la fois**, éteignez les VM dont vous n'avez pas besoin, fermez les applications lourdes (navigateur avec beaucoup d'onglets, jeux…), et réservez à Windows Server **2 Go** de mémoire au lieu de 4 (bouton **Modifier CPU / RAM / disque**) si le lanceur affiche la mémoire en rouge.
- Les machines **redémarrent plusieurs fois** (surtout les serveurs Windows) : c'est normal.
- Attendez de voir l'**écran de connexion** avant de vous connecter.
- La mention **Allumée** ou **Éteinte** dans « 3. Mes VMs » indique l'état de chaque machine.
- Quand vous modifiez les ressources d'une VM (bouton **Ressources**), la partition est agrandie automatiquement, y compris sous Windows.

## Se connecter à vos machines

Pour voir l'écran d'une machine, cliquez sur le bouton **Fenêtre** de sa ligne dans « 3. Mes VMs ».

| Machine | Compte |
| --- | --- |
| Windows et Debian | Le compte affiché dans la description du modèle, ou celui que vous avez choisi dans le champ « Utilisateur » à la création (par défaut `labo`). Les comptes ont les droits d'administrateur. Sous Windows, le compte `Administrateur` intégré est aussi actif, avec le même mot de passe |
| pfSense | `admin`, avec le mot de passe donné par votre enseignant ou celui que vous avez choisi à l'installation de pfSense |

Le clavier des machines est en **AZERTY**. Sous Linux, `sudo` et `su -` demandent le mot de passe du compte.

**Avec VirtualBox : fermer la fenêtre d'une VM.** VirtualBox propose de sauvegarder l'état de la machine ou de l'éteindre. Pour garder la machine allumée, réduisez la fenêtre au lieu de la fermer. Le copier-coller entre votre PC et la VM fonctionne dans les deux sens (machines avec interface graphique). Sur une Debian en ligne de commande, il n'y a pas de copier-coller dans la console : connectez-vous-y en SSH depuis une autre VM (`ssh labo@<adresse>`).

**Ouvrir l'interface web de pfSense.** Depuis une machine du réseau **lan_server** (le premier réseau), ouvrez le navigateur sur `https://10.10.10.1` et connectez-vous avec le compte `admin`.

## Gérer vos machines

![Parties 3 et 4 de la page du lanceur](ecran-2.png)

Tout se passe dans « 3. Mes VMs ». Chaque ligne propose, selon l'état de la machine :

- **Démarrer** ou **Arrêter** la machine ;
- **Fenêtre** : ouvrir l'écran de la machine allumée ;
- **Ressources** : modifier les processeurs, la mémoire et le disque (le disque de pfSense ne peut pas être modifié). ;
- **Ne plus gérer** (VM adoptées seulement) : retire la machine de VM Factory sans la modifier ni la supprimer ; elle retourne dans **Autres VM** ;
- **Supprimer** : la machine et son disque sont effacés définitivement.

Les images téléchargées restent sur votre PC et servent aux prochaines machines.

**Quitter VM Factory.** Fermez l'onglet (le lanceur s'arrête seul après quelques secondes) ou utilisez le bouton d'arrêt en haut à droite pour un arrêt immédiat. Vos machines continuent de tourner dans l'hyperviseur ; pour revenir, relancez le lanceur. Attendez de préférence la fin d'une création avant de quitter. Si vous devez vraiment partir, le bouton d'arrêt propose **Tout arrêter** : le téléchargement en cours et les machines en cours de création (ou de mise à jour) sont supprimés avec leurs fichiers, puis le lanceur se ferme. Vos autres machines ne sont pas touchées.

### Garder une machine : l'exporter en .ova

Un fichier `.ova` se garde (clé USB, autre PC) et permet de recréer la machine à volonté. Arrêtez la machine, puis :

- **VirtualBox :** Fichier, Exporter un appareil virtuel, choisir la machine (son nom commence par `vmf-`), puis Exporter.
- **VMware Workstation :** Fichier, Exporter vers OVF, avec un nom qui se termine par `.ova`.

Pour la recréer : Fichier, Importer un appareil virtuel (VirtualBox) ou Fichier, Ouvrir (VMware). Elle garde ses comptes, ses logiciels et son adresse IP, mais n'est plus gérée par VM Factory. Comptez quelques minutes pour une Debian, jusqu'à 20 minutes et plusieurs Go pour un Windows.

## Étape 7 : ajouter des logiciels dans vos machines

La partie **4. Ajouter des logiciels** installe un logiciel dans une machine **déjà créée**, ou créée hors de VM Factory (VM « adoptée »). La liste des logiciels est tenue à jour par votre enseignant sur le serveur : elle peut s'allonger sans que vous ayez à retélécharger le lanceur.

### Les logiciels proposés

| Logiciel | Machines | Contenu |
| --- | --- | --- |
| Serveur web Nginx | Linux | Nginx avec une page d'accueil (nom et adresse de la machine) |
| Serveur web Apache | Linux | Apache avec PHP et une page d'accueil |
| GLPI (gestion de parc et assistance) | Linux | Gestion de parc informatique et assistance, avec sa base de données MariaDB. Il devient le site principal de la machine (`http://<adresse>/`). Prévoir 5 à 10 minutes et au moins 1,5 Go d'espace libre |
| Agent GLPI (inventaire) | Linux (Debian, AlmaLinux), Windows | Envoie l'inventaire de la machine à un serveur GLPI : saisissez son adresse (par exemple `http://10.10.10.252/`) |
| Docker | Linux | Installe Docker. Reconnectez-vous ensuite à la VM pour utiliser `docker` sans `sudo` (essai : `docker run hello-world`, qui a besoin d'Internet) |
| Serveur FTP (vsftpd) | Linux | Serveur FTP |
| MariaDB + phpMyAdmin | Linux | Base de données MariaDB et son interface web phpMyAdmin |
| Partage de fichiers Samba | Linux | Partage de fichiers compatible Windows. Depuis une Debian GUI : gestionnaire de fichiers, Ctrl+L, `smb://<adresse>/partage` |
| WordPress | Linux | Site WordPress |
| Zabbix (serveur de supervision) | Linux | Serveur de supervision Zabbix |
| Agent Zabbix | Linux (Debian, AlmaLinux), Windows | Agent à installer sur les machines à superviser : saisissez l'adresse du serveur Zabbix. Dans Zabbix, modèle *Linux by Zabbix agent* ou *Windows by Zabbix agent* (version active si la VM est en DHCP) |
| Cockpit (administration web) | Linux (Debian, AlmaLinux) | Administration de la machine depuis un navigateur : `https://<adresse>:9090`, avec le compte de la VM. L'avertissement de certificat est normal ; « Activez l'accès administrateur » donne les droits sudo |
| Ansible (machine de contrôle) | Linux (Debian, AlmaLinux) | Pilote d'autres VM par SSH. Dossier `~/ansible` prêt (inventaire, premier playbook). Copiez la clé vers chaque VM (`ssh-copy-id labo@<adresse>`), puis `cd ~/ansible && ansible lab -m ping`. Pour agir en root : ajoutez `-b -K` (mot de passe sudo du compte sur les VM gérées) |
| Serveur DHCP Kea | AlmaLinux | Serveur DHCP. **Un seul serveur DHCP par réseau** : désactivez d'abord celui de pfSense sur le réseau servi. Pour servir un autre réseau, activez le relais DHCP de pfSense vers cette VM |
| Serveur FreeIPA (annuaire) | AlmaLinux | Annuaire Linux (comptes, Kerberos, certificats, DNS). **Avant** : mémoire à 4 Go (bouton Ressources). 10 à 20 minutes. Notez le nom complet affiché à la fin ; interface web `https://<nom complet>/`, compte `admin` |
| Client FreeIPA | AlmaLinux | Inscrit la VM dans le domaine FreeIPA (adresse et nom complet du serveur). Les comptes créés dans FreeIPA peuvent ensuite s'y connecter |
| Outils d'administration | Windows | PuTTY, WinSCP, Notepad++, 7-Zip et Wireshark. Ils se trouvent dans « Toutes les applications » du menu Démarrer (la recherche Windows est désactivée sur ces VM). Pour capturer avec Wireshark, installez Npcap depuis npcap.com |
| Clients Telnet et TFTP | Windows | Active les clients Telnet et TFTP |

La liste ne montre que les logiciels prévus pour le système de la VM choisie : les serveurs web, GLPI, WordPress… sont prévus pour Debian ; Kea et FreeIPA pour AlmaLinux.

Un logiciel incompatible avec un autre déjà installé (même port 80, par exemple Nginx après GLPI) est grisé, avec le message « Incompatible avec… ». pfSense, les machines éteintes et les machines sans outils invités ne sont pas concernés.

### Installer un logiciel

1. **Démarrez la machine** et attendez son bureau ou son invite de connexion.
2. Dans la partie 4, choisissez la **VM**, puis le **logiciel**. La liste ne montre que les logiciels compatibles avec le système de la VM. La mention « · installé » ou « · mise à jour disponible » apparaît à côté du nom quand c'est déjà fait.
3. Remplissez les paramètres éventuels : laissés vides, ils prennent les valeurs par défaut indiquées dans le libellé. Un champ marqué * est obligatoire (par exemple l'adresse du serveur pour les agents GLPI et Zabbix).
4. **Compte de la VM** et **mot de passe de ce compte** : laissez vides pour une VM créée par VM Factory. Pour une VM adoptée, ou si vous avez changé le mot de passe, saisissez-les.
5. Cliquez sur **Installer** (ou **Mettre à jour** / **Réparer** : Réparer relance le script et répare l'installation sans effacer les données). Le journal défile ; à la fin s'affiche « <logiciel> est installé dans <VM> » et, selon le logiciel, l'adresse à ouvrir et les comptes.

**Sous VirtualBox**, le journal s'affiche en direct. **Sous VMware**, il s'affiche à la fin de l'installation.

**Comptes des logiciels.** GLPI, Zabbix, WordPress et phpMyAdmin utilisent par défaut le compte du laboratoire, `labo` avec le mot de passe indiqué dans le libellé du champ (modifiable dans le formulaire). Ces comptes sont fixés à la **première** installation ; une mise à jour ne change pas les mots de passe. GLPI conserve ses comptes de démonstration (`tech`, `normal`, `post-only`) ; Zabbix s'affiche en français.

**Mettre à jour.** La mention « script version 1.4 » est la version du **script d'installation** publié par l'enseignant, pas celle du logiciel. Quand l'enseignant publie une nouvelle version du script, la VM affiche « Mise à jour disponible » et le bouton devient **Mettre à jour**.

### Si l'installation échoue

| Message | Solution |
| --- | --- |
| « les outils invités de la VM ne répondent pas » | La VM n'est pas encore démarrée jusqu'au bout, ou ses outils invités sont absents. Attendez le bureau. Une Debian en ligne de commande créée avant le 18 novembre doit être recréée. Pour une VM adoptée, installez ses Guest Additions (VirtualBox) ou ses VMware Tools |
| « compte ou mot de passe refusé » | Saisissez le bon compte et le bon mot de passe. Un Windows 11 créé avant le 18 novembre : dans la VM, ouvrez PowerShell en administrateur et tapez `net user Administrateur <mot de passe de la VM> /active:yes` |
| « sudo a refusé le mot de passe » | Saisissez le bon mot de passe du compte Linux |
| « … a échoué (code N) » | Lisez le journal affiché : il indique l'erreur. Le journal reste aussi dans la VM : `/var/log/vmfactory/<logiciel>.log` (Linux) ou `C:\ProgramData\VMFactory\logs\<logiciel>.log` (Windows) |

## Libérer de la place, travailler sans réseau

**Libérer de la place.** Supprimez d'abord vos laboratoires dans « 3. Mes VMs ». Puis, dans « 1. Mon environnement », la zone des images téléchargées permet de supprimer une image ou de **Vider** toutes les images. La prochaine création retéléchargera l'image dont elle a besoin.

**Partager une image avec un camarade.** Si le réseau de l'établissement est saturé, un camarade qui a déjà téléchargé une image peut vous la donner (clé USB, disque externe, partage réseau) :

1. Chez lui : **Ouvrir le dossier** (images), puis copier le dossier du modèle.
2. Chez vous : **Ouvrir le dossier**, puis y coller ce dossier. Le chemin doit être identique.
3. Créez la VM normalement : l'image est reconnue, rien n'est téléchargé.

**Sans réseau.** Si le lanceur a déjà été ouvert une fois, il démarre en mode hors ligne : seules les images déjà présentes sur votre PC sont utilisables. Pour préparer un PC qui n'a jamais joint le serveur, copiez le dossier `cache` complet d'un PC qui a déjà téléchargé les images :

| Système | Dossier de données |
| --- | --- |
| Windows | `%LOCALAPPDATA%\VMFactory\` (tapez ce chemin dans la barre d'adresse de l'explorateur) |
| Linux | `~/.local/share/vmfactory/` |

## Option : installer le certificat de l'établissement

Pour ne plus voir d'avertissement de sécurité dans votre navigateur sur les sites de l'établissement, téléchargez le certificat `Labo-CA.crt` depuis la page d'accueil de VM Factory. Le lanceur, lui, n'en a pas besoin.

- **Windows :** double-cliquez sur le fichier, **Installer le certificat**, **Utilisateur actuel**, **Placer tous les certificats dans le magasin suivant**, **Autorités de certification racines de confiance**.
- **Linux :**

```
sudo cp Labo-CA.crt /usr/local/share/ca-certificates/
sudo update-ca-certificates
```

- **Firefox :** Paramètres, Vie privée et sécurité, Certificats, **Importer**.

## Ça ne marche pas ?

| Problème | Solution |
| --- | --- |
| La page `vmfactory.labo.internal` ne s'ouvre pas | Vérifiez que le VPN est connecté, ou que vous êtes branché sur le bon réseau. Le serveur de l'établissement n'est pas visible depuis un autre réseau |
| Windows bloque le lanceur (SmartScreen) | Informations complémentaires, puis Exécuter quand même |
| « Aucun hyperviseur détecté » | Installez VirtualBox 7 ou VMware Workstation, puis relancez le lanceur |
| Les VM sont très lentes avec VirtualBox | Sous Windows, Hyper-V, WSL2 ou « Intégrité de la mémoire » ralentissent VirtualBox : désactivez-les, ou utilisez VMware Workstation |
| Mémoire presque pleine | Arrêtez une VM ou réduisez sa mémoire (Ressources) |
| La configuration des machines est très longue | Le PC manque de mémoire : voir l'étape 6 (une machine Windows à la fois, moins de mémoire pour Windows Server, VM inutiles éteintes) |
| Vous ne voulez plus télécharger une image | Bouton **Annuler le téléchargement** sous les barres de progression : rien n'est créé |
| Le lanceur refuse de créer un contrôleur de domaine (« le nom NetBIOS du domaine… ») | Le nom de la machine est celui du domaine : renommez la VM (par exemple `srv-dc`) ou remplissez le champ Nom NetBIOS |
| Un Windows Server avec Active Directory reste en « WORKGROUP » | VM créée avec un ancien lanceur, sous le même nom que le domaine : supprimez-la et recréez-la avec un autre nom |
| Erreur de téléchargement | Relancez la création : le téléchargement reprend là où il s'est arrêté |
| Nom déjà utilisé | Choisissez un autre nom, ou supprimez l'ancienne machine du même nom |
| Une VM n'a pas la bonne adresse IP ou pas de services | Attendez la fin des redémarrages. Sinon, donnez le fichier journal de la VM à votre enseignant : `C:\ProgramData\LabInit\lab-init.log` (Windows) ou `/var/log/lab-init.log` (Linux) |
| La page du lanceur s'est fermée | Le lanceur s'arrête seul quelques secondes après la fermeture de l'onglet. Relancez le programme : il rouvre la même page. Journal du lanceur sous Windows : `%LOCALAPPDATA%\VMFactory\launcher.log` |
| Un bandeau orange propose une nouvelle version | Cliquez sur le lien, téléchargez le nouveau lanceur et lancez-le (voir l'étape 3). Sous Windows, lancez le fichier « (1).exe » puis supprimez l'ancien |
| Avec VMware, une VM supprimée apparaît encore, ou un réseau est introuvable | Fermez VMware Workstation : il déclare les réseaux au moment de sa fermeture, et les VM supprimées disparaissent de sa liste |
| La case « IP dynamique » est grisée | Aucun serveur DHCP n'existe sur ce réseau : ajoutez un serveur ou un relais DHCP sur pfSense, ou une VM avec la fonctionnalité Serveur DHCP |
| Impossible d'installer un logiciel (partie 4) | Voir l'étape 7, « Si l'installation échoue » |
| Le copier-coller ne marche pas | Arrêtez la VM depuis le lanceur puis redémarrez-la. Sur une Debian en ligne de commande, passez par SSH |
| Une VM reste bloquée plus de 5 minutes au premier démarrage | Arrêtez-la depuis le lanceur puis redémarrez-la |
| Erreur de verrou apt ou dpkg dans le journal d'un logiciel | La VM finissait ses mises à jour : relancez l'installation (le lanceur attend maintenant tout seul) |

## Lexique

| Mot | Signification simple |
| --- | --- |
| VM (machine virtuelle) | Ordinateur simulé dans un logiciel sur votre PC |
| Hyperviseur | Logiciel qui fait tourner les VM : VirtualBox ou VMware Workstation |
| Lanceur | Le programme VM Factory que vous téléchargez et lancez |
| Image / modèle | Fichier qui sert de base pour créer une VM ; téléchargé une seule fois |
| VPN | Connexion sécurisée vers le réseau de l'établissement |
| pfSense | Routeur et pare-feu de votre laboratoire |
| lan_client, lan_server, lan_dmz | Les trois réseaux internes créés par pfSense |
| DMZ | Zone réseau réservée aux serveurs accessibles de l'extérieur, séparée du reste |
| NAT | Mode réseau où la VM accède à Internet via votre PC |
| Bridge | Mode réseau où la VM apparaît directement sur le réseau de l'établissement |
| DHCP | Service qui distribue automatiquement les adresses IP |
| DNS | Service qui traduit un nom en adresse IP |
| Active Directory | Annuaire Windows qui gère un domaine : comptes, ordinateurs |
| NetBIOS | Nom court (15 caractères au maximum) d'une machine ou d'un domaine Windows |
| SHA256 | Empreinte qui permet de vérifier qu'un fichier n'est pas abîmé |
| Outils invités | Logiciels installés dans la VM (Guest Additions, VMware Tools) : écran adapté, presse-papiers, et installation de logiciels depuis le lanceur |
| Script d'installation | Programme publié par l'enseignant qui installe un logiciel dans une VM (partie 4) |
| VM adoptée | Machine créée hors de VM Factory, que le lanceur reconnaît quand même |
| Fichier .ova | Archive standard contenant une VM complète, à importer dans VirtualBox ou VMware |
| Ne plus gérer | Retirer une VM adoptée du lanceur sans la modifier |
