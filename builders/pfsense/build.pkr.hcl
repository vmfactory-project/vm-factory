# Builder « pfsense » : installe pfSense CE (UFS) dans QEMU/KVM en « tapant au clavier » dans l'installeur,
# puis dépose la configuration de base et l'agent labinit dans le système installé.
#
# ⚠ C'est le builder le plus fragile : il dépend des écrans de l'installeur pfSense et de leur durée.
#   Si une étape se décale : lancez « vmfactory build pfsense --gui », regardez où la saisie se perd,
#   puis ajustez boot_wait_s / install_wait_s ou les touches de boot_command ci-dessous.
#   Si l'installation automatique échoue : installer à la main et importer le disque avec « vmfactory publish --disk ».

packer {
  required_plugins {
    qemu = {
      version = ">= 1.1.0"
      source  = "github.com/hashicorp/qemu"
    }
  }
}

variable "iso_url"        { type = string }
variable "iso_checksum"   { type = string }
variable "template_dir"   { type = string }
variable "agents_dir"     { type = string }
variable "output_dir"     { type = string }
variable "cpus"           { type = number }
variable "memory"         { type = number }
variable "disk_size"      { type = string }
variable "accelerator"    { type = string }
variable "headless"       { type = bool }
variable "nic_model" {
  type    = string
  default = "e1000"
}
# --- réglages de temps (secondes), ajustables dans [build] de template.toml
variable "boot_wait_s" {
  type    = number
  default = 75 # du démarrage à l'écran « Copyright and distribution notice »
}
variable "install_wait_s" {
  type    = number
  default = 240 # durée de la copie des fichiers sur le disque
}

source "qemu" "pfsense" {
  iso_url          = var.iso_url
  iso_checksum     = var.iso_checksum
  output_directory = var.output_dir
  vm_name          = "disk.qcow2"
  format           = "qcow2"
  accelerator      = var.accelerator
  headless         = var.headless
  cpus             = var.cpus
  memory           = var.memory
  disk_size        = var.disk_size
  disk_interface   = "ide" # sur q35 : le disque est branché sur le SATA de la carte mère
  net_device       = var.nic_model # e1000 -> l'interface s'appellera em0 dans pfSense, partout
  machine_type     = "q35" # q35 = contrôleur SATA intégré (le type "pc" refuse if=sata) ; reste en BIOS

  http_content = {
    "/post-install.sh" = file("${var.template_dir}/post-install.sh")
    "/config-base.xml" = file("${var.template_dir}/config-base.xml")
    "/labinit.sh"      = file("${var.agents_dir}/freebsd/labinit.sh")
  }

  communicator = "none" # pas de SSH pendant l'installation : la VM s'éteint seule à la fin

  boot_wait = "${var.boot_wait_s}s"
  boot_command = [
    "<enter><wait5>",             # Copyright : Accept
    "<enter><wait5>",             # Menu : Install
    "<enter><wait5>",             # Keymap : par défaut
    "<down><enter><wait5>",       # Partitionnement : Auto (UFS)
    "<enter><wait5>",             # Disque entier
    "<enter><wait5>",             # Schéma de partitions (GPT)
    "<enter><wait5>",             # Finish
    "<enter><wait${var.install_wait_s}s>", # Commit puis installation
    "y<wait5>",                   # « ouvrir un shell dans le nouveau système ? » -> Yes
    "dhclient em0<enter><wait15>",
    "fetch -o /tmp/pi.sh http://{{ .HTTPIP }}:{{ .HTTPPort }}/post-install.sh<enter><wait5>",
    "sh /tmp/pi.sh http://{{ .HTTPIP }}:{{ .HTTPPort }}<enter><wait15>",
    "poweroff<enter>",
  ]

  shutdown_timeout = "10m"
}

build {
  sources = ["source.qemu.pfsense"]
}
