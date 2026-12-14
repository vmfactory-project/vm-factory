#!/bin/bash
# Agent Zabbix 2 (Debian ou AlmaLinux / Red Hat) : dépôt officiel, serveur indiqué pour les vérifications passives (Server) et actives (ServerActive).
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
SRV="${VMF_P_SERVER:-}"
ZV="${VMF_P_ZABBIX_VERSION:-8.0}"
[ -n "$SRV" ] || { echo "Indiquez l'adresse IP du serveur Zabbix"; exit 1; }
[[ "$ZV" =~ ^[0-9]+\.[0-9]+$ ]] || { echo "Version de Zabbix invalide (ex. 8.0, 7.0)"; exit 1; }
if command -v dnf >/dev/null 2>&1; then
  # AlmaLinux / Red Hat : dépôt officiel Zabbix pour la version majeure du système (el10…)
  . /etc/os-release
  EL="${VERSION_ID%%.*}"
  if ! rpm -q zabbix-release >/dev/null 2>&1; then
    ok=0
    for d in alma rhel centos; do
      url="https://repo.zabbix.com/zabbix/$ZV/release/$d/$EL/noarch/zabbix-release-latest-$ZV.el$EL.noarch.rpm"
      if rpm -Uvh "$url"; then ok=1; break; fi
    done
    [ "$ok" = 1 ] || { echo "Dépôt Zabbix $ZV introuvable pour el$EL (repo.zabbix.com/zabbix/$ZV/release/)"; exit 1; }
    dnf clean all >/dev/null
  fi
  # EPEL fournit aussi des paquets zabbix : ils sont exclus pour garder ceux du dépôt officiel
  f=/etc/yum.repos.d/epel.repo
  if [ -f "$f" ] && ! grep -q '^excludepkgs=zabbix' "$f"; then sed -i '/^\[epel\]/a excludepkgs=zabbix*' "$f"; fi
  dnf -y install zabbix-agent2
else
  apt-get update
  apt-get install -y curl
  if ! dpkg -s zabbix-release >/dev/null 2>&1; then
    tmp=$(mktemp -d -p /var/tmp zabbix.XXXXXX)
    trap 'rm -rf "$tmp"' EXIT
    url="https://repo.zabbix.com/zabbix/$ZV/release/debian/pool/main/z/zabbix-release/zabbix-release_latest_${ZV}+debian13_all.deb"
    curl -fsSL --retry 3 -o "$tmp/zabbix-release.deb" "$url" || { echo "Dépôt Zabbix $ZV introuvable pour Debian 13 ($url)"; exit 1; }
    dpkg -i "$tmp/zabbix-release.deb"
    apt-get update
  fi
  apt-get install -y zabbix-agent2
fi
conf=/etc/zabbix/zabbix_agent2.conf
set_opt() { if grep -q "^$1=" "$conf"; then sed -i "s|^$1=.*|$1=$2|" "$conf"; else echo "$1=$2" >> "$conf"; fi; }
set_opt Server "$SRV"
set_opt ServerActive "$SRV"
set_opt Hostname "$(hostname)"
systemctl enable zabbix-agent2
if command -v firewall-cmd >/dev/null 2>&1 && systemctl is-active --quiet firewalld; then
  firewall-cmd -q --permanent --add-port=10050/tcp && firewall-cmd -q --reload && echo "Pare-feu : port 10050/tcp ouvert"
fi
systemctl restart zabbix-agent2
sleep 2
systemctl is-active --quiet zabbix-agent2 || { echo "L'agent Zabbix ne démarre pas : journalctl -u zabbix-agent2"; exit 1; }
echo "Agent Zabbix actif (hôte $(hostname), serveur $SRV, port 10050)"
