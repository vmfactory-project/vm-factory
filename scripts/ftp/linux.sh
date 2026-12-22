#!/bin/bash
# Serveur FTP vsftpd : comptes locaux, enfermés dans leur dossier personnel, écriture autorisée, mode passif.
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
apt-get update
apt-get install -y vsftpd
cat > /etc/vsftpd.conf <<'CONF'
# Généré par VM Factory (script « Serveur FTP »)
listen=YES
listen_ipv6=NO
anonymous_enable=NO
local_enable=YES
write_enable=YES
local_umask=022
dirmessage_enable=YES
use_localtime=YES
xferlog_enable=YES
connect_from_port_20=YES
chroot_local_user=YES
allow_writeable_chroot=YES
secure_chroot_dir=/var/run/vsftpd/empty
pam_service_name=vsftpd
pasv_enable=YES
pasv_min_port=40000
pasv_max_port=40100
utf8_filesystem=YES
CONF
systemctl enable vsftpd
systemctl restart vsftpd
sleep 1
ss -ltn | grep -q ':21 ' || { echo "vsftpd n'écoute pas sur le port 21"; exit 1; }
echo "vsftpd écoute sur le port 21"
