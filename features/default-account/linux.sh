#!/bin/bash
# Compte de connexion (Linux). Le compte du modèle a déjà été renommé par l'agent (ex. student -> labo) ; ici :
#  - sudo demande le mot de passe du compte (les images actuelles l'autorisent sans mot de passe) ;
#  - root reçoit le mot de passe du compte de connexion : « su - » le demande (root était verrouillé).
set -e
who="${LAB_LOGIN_USER:-$LAB_USER}"
if [ -n "$who" ] && id "$who" >/dev/null 2>&1; then
    printf '%s ALL=(ALL:ALL) ALL\n' "$who" > /etc/sudoers.d/90-lab.tmp
    chmod 440 /etc/sudoers.d/90-lab.tmp
    if visudo -cf /etc/sudoers.d/90-lab.tmp >/dev/null; then
        mv /etc/sudoers.d/90-lab.tmp /etc/sudoers.d/90-lab
        echo "sudo : mot de passe demandé pour $who"
    else
        rm -f /etc/sudoers.d/90-lab.tmp
        echo "sudoers invalide, inchangé" >&2
    fi
fi
# Autres règles « sans mot de passe » éventuelles de l'image pour ce compte
for f in /etc/sudoers.d/*; do
    [ -f "$f" ] && [ "$f" != /etc/sudoers.d/90-lab ] && grep -q NOPASSWD "$f" && grep -q "^$who " "$f" && sed -i "/^$who .*NOPASSWD/d" "$f" && echo "règle NOPASSWD retirée de $f"
done
# Debian 13 : le générateur SSH de systemd cherche un canal AF_VSOCK (absent sous VirtualBox/VMware) et l'écrit sur
# la console à chaque rechargement de systemd (« Failed to query local AF_VSOCK CID »). Sans effet sur SSH : on le coupe.
if [ -x /usr/lib/systemd/system-generators/systemd-ssh-generator ] && [ ! -e /etc/systemd/system-generators/systemd-ssh-generator ]; then
    mkdir -p /etc/systemd/system-generators
    ln -s /dev/null /etc/systemd/system-generators/systemd-ssh-generator
    echo "générateur systemd-ssh (AF_VSOCK) désactivé"
fi
# Nom complet (hostname -f) : nom.domaine dans /etc/hosts (domaine du labo, ou celui de la jonction au domaine)
dom="${LAB_F_AD_JOIN_DOMAIN:-labo.internal}"
if [ -n "${LAB_HOSTNAME:-}" ]; then
    sed -i '/^127\.0\.1\.1[[:space:]]/d' /etc/hosts
    echo "127.0.1.1 $LAB_HOSTNAME.$dom $LAB_HOSTNAME" >> /etc/hosts
    echo "nom complet : $LAB_HOSTNAME.$dom"
fi
# Domaine de recherche DNS : les images Debian d'avant le 30/11/2026 écrivent encore « search labo.local »
if grep -q '^search labo\.local$' /etc/resolv.conf 2>/dev/null; then
    sed -i "s/^search labo\.local$/search $dom/" /etc/resolv.conf && echo "domaine de recherche DNS : $dom"
fi
# Debian GUI : le bouton d'arrêt (« Arrêter » dans le lanceur) éteint directement, sans la fenêtre « Déconnexion de … »
# de Xfce, qui faisait attendre l'arrêt forcé. Pris en compte au démarrage suivant de la session.
if [ -d /etc/xdg/xfce4 ]; then
    mkdir -p /etc/xdg/xfce4/xfconf/xfce-perchannel-xml
    cat > /etc/xdg/xfce4/xfconf/xfce-perchannel-xml/xfce4-power-manager.xml <<'XML'
<?xml version="1.0" encoding="UTF-8"?>
<channel name="xfce4-power-manager" version="1.0">
  <property name="xfce4-power-manager" type="empty">
    <property name="power-button-action" type="uint" value="4"/>
    <property name="logind-handle-power-key" type="bool" value="true"/>
  </property>
</channel>
XML
    for h in /home/*; do
        f="$h/.config/xfce4/xfconf/xfce-perchannel-xml/xfce4-power-manager.xml"
        [ -f "$f" ] && rm -f "$f"      # réglage propre à l'utilisateur : on revient au réglage du système
    done
    echo "bouton d'arrêt : extinction directe"
fi
# Debian GUI : l'écran de connexion présélectionne le compte de connexion (sinon il s'ouvre sur « Autre… ») :
# dernier utilisateur mémorisé par lightdm-gtk-greeter (déjà écrit au début du démarrage par lab.env ; repris ici). Les fiches d'AccountsService de comptes qui n'existent plus
# (compte du modèle renommé par l'agent, ex. student -> labo) sont retirées pour que la liste soit juste.
if [ -d /etc/lightdm ] && [ -n "$who" ] && id "$who" >/dev/null 2>&1; then
    st=/var/lib/lightdm/.cache/lightdm-gtk-greeter
    mkdir -p "$st"
    printf '[greeter]\nlast-user=%s\n' "$who" > "$st/state"
    id lightdm >/dev/null 2>&1 && chown -R lightdm:lightdm /var/lib/lightdm/.cache
    for f in /var/lib/AccountsService/users/*; do
        [ -f "$f" ] && ! id "$(basename "$f")" >/dev/null 2>&1 && rm -f "$f" && echo "fiche AccountsService retirée : $(basename "$f")"
    done
    systemctl try-restart accounts-daemon >/dev/null 2>&1 || true
    echo "écran de connexion : compte $who présélectionné"
    # Au 1er démarrage, l'écran de connexion s'affiche avant que la liste des comptes connaisse le compte renommé :
    # il reste sur « Autre… » (constaté le 15/12). On le relance pour qu'il présélectionne le compte, mais SEULEMENT
    # si personne n'a ouvert de session (graphique ou console) : jamais de session fermée sous les yeux de l'utilisateur.
    # Images refaites après le 15/12 : lightdm attend la liste des comptes (10-lab-accounts.conf) : rien à relancer.
    if systemctl is-active --quiet lightdm && [ ! -f /etc/systemd/system/lightdm.service.d/10-lab-accounts.conf ]; then
        busy=0
        for s in $(loginctl list-sessions --no-legend 2>/dev/null | awk '{print $1}'); do
            [ "$(loginctl show-session "$s" -p Class --value 2>/dev/null)" = user ] && busy=1
        done
        if [ "$busy" = 0 ]; then
            { (sleep 2; systemctl restart lightdm) >/dev/null 2>&1 & }
            echo "écran de connexion relancé (aucune session ouverte)"
        else
            echo "écran de connexion non relancé : une session est ouverte"
        fi
    fi
fi
# Debian GUI : plus d'ouverture de session automatique (demande du 15/12). Le lanceur la retire déjà au tout début
# du démarrage (fin de lab.env, voir lightdmEarly dans launcher/internal/plan/plan.go), avant l'écran de connexion.
# Ici, simple filet pour une VM créée par un ancien lanceur : effet au démarrage suivant. On ne relance PAS l'écran
# de connexion : cela fermerait la session que l'utilisateur est peut-être déjà en train d'utiliser.
if [ -f /etc/lightdm/lightdm.conf.d/50-lab-autologin.conf ]; then
    rm -f /etc/lightdm/lightdm.conf.d/50-lab-autologin.conf
    printf '[Seat:*]\ngreeter-hide-users=false\n' > /etc/lightdm/lightdm.conf.d/50-lab-greeter.conf
    echo "ouverture de session automatique retirée (effet au prochain démarrage)"
fi
if [ -n "${LAB_ADMIN_PASSWORD:-}" ]; then
    echo "root:$LAB_ADMIN_PASSWORD" | chpasswd
    echo "root : mot de passe défini (celui du compte de connexion)"
fi
exit 0
