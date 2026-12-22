#!/bin/bash
# Ansible (ansible-core, paquet de la distribution) et dossier ~/ansible prêt à l'emploi pour le compte de la VM.
# Relancé : paquet à jour ; inventaire réécrit seulement si des adresses sont données ; clé SSH et fichiers gardés.
set -euo pipefail
fail() { echo "$*"; exit 1; }
if command -v dnf >/dev/null 2>&1; then
  dnf -y install ansible-core
else
  export DEBIAN_FRONTEND=noninteractive
  apt-get update
  apt-get install -y ansible-core
fi
U="${SUDO_USER:-}"
[ -n "$U" ] && [ "$U" != root ] || U=$(getent passwd 1000 | cut -d: -f1)
[ -n "$U" ] || fail "Compte de la VM introuvable"
H=$(getent passwd "$U" | cut -d: -f6)
G=$(id -gn "$U")
dir="$H/ansible"
mkdir -p "$dir" "$H/.ssh"
chmod 700 "$H/.ssh"
[ -f "$H/.ssh/id_ed25519" ] || ssh-keygen -q -t ed25519 -N '' -C "$U@$(hostname -s) (ansible)" -f "$H/.ssh/id_ed25519"

hosts="${VMF_P_HOSTS:-}"
if [ -n "$hosts" ] || [ ! -f "$dir/inventory.ini" ]; then
  {
    echo "# Inventaire Ansible : une VM par ligne, dans le groupe [lab]"
    echo "[lab]"
    for h in $hosts; do
      [[ "$h" =~ ^[A-Za-z0-9.-]+$ ]] || fail "Adresse invalide : $h"
      echo "$h"
    done
    echo
    echo "[lab:vars]"
    echo "ansible_user=$U"
  } > "$dir/inventory.ini"
fi
[ -f "$dir/ansible.cfg" ] || cat > "$dir/ansible.cfg" <<CFG
[defaults]
inventory = inventory.ini
host_key_checking = False
interpreter_python = auto_silent
# Commandes en root sur les VM : ajouter -b -K (-K demande le mot de passe sudo du compte sur les VM gérées)
CFG
[ -f "$dir/ping.yml" ] || cat > "$dir/ping.yml" <<'YML'
# Premier playbook : vérifie la connexion et affiche le système de chaque VM du groupe lab
- name: Tester les VM du labo
  hosts: lab
  gather_facts: true
  tasks:
    - name: Connexion
      ansible.builtin.ping:
    - name: Système
      ansible.builtin.debug:
        msg: "{{ inventory_hostname }} : {{ ansible_distribution }} {{ ansible_distribution_version }}"
YML
chown -R "$U:$G" "$dir" "$H/.ssh"
command -v restorecon >/dev/null 2>&1 && restorecon -RF "$H/.ssh" "$dir" || true
ansible --version | head -1
echo "Dossier prêt : $dir (inventory.ini, ansible.cfg, ping.yml), clé SSH $H/.ssh/id_ed25519"
echo "Ensuite, en $U : ssh-copy-id $U@<adresse> pour chaque VM, puis cd ~/ansible && ansible lab -m ping"
