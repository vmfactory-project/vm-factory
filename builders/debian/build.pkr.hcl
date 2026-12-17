# Builder « debian » : installe Debian automatiquement (preseed) dans QEMU/KVM.
# Le disque est en SATA et la carte réseau en e1000 : le même matériel que celui que le lanceur
# déclarera dans VirtualBox et VMware -> la VM démarre telle quelle partout, sans conversion de pilotes.

packer {
  required_plugins {
    qemu = {
      version = ">= 1.1.0"
      source  = "github.com/hashicorp/qemu"
    }
  }
}

# --- Variables communes (renseignées par « vmfactory build » à partir de template.toml)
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
variable "admin_user"     { type = string }
variable "admin_password" {
  type      = string
  sensitive = true
}
# --- Variable propre à ce builder (section [build] de template.toml)
variable "preseed" {
  type    = string
  default = "preseed.cfg"
}

source "qemu" "debian" {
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
  net_device       = var.nic_model
  machine_type     = "q35" # q35 = contrôleur SATA intégré (le type "pc" refuse if=sata) ; reste en BIOS

  # Le preseed est rendu avec l'utilisateur/mot de passe du template, puis servi à l'installeur
  http_content = {
    "/preseed.cfg" = templatefile("${var.template_dir}/${var.preseed}", {
      user     = var.admin_user
      password = var.admin_password
    })
  }

  boot_wait = "8s"
  boot_command = [
    "<esc><wait>",
    "auto url=http://{{ .HTTPIP }}:{{ .HTTPPort }}/preseed.cfg ",
    "net.ifnames=0 biosdevname=0 ",
    "keyboard-configuration/xkb-keymap=fr console-setup/layoutcode=fr ",
    "<enter>"
  ]

  ssh_username     = var.admin_user
  ssh_password     = var.admin_password
  ssh_timeout      = "60m"
  shutdown_command = "echo '${var.admin_password}' | sudo -S systemctl poweroff"
}

build {
  sources = ["source.qemu.debian"]

  # Le dossier de destination doit exister avant l'envoi (sinon scp : "Is a directory")
  provisioner "shell" {
    inline = ["mkdir -p /tmp/labagent"]
  }

  provisioner "file" {
    source      = "${var.agents_dir}/linux/"
    destination = "/tmp/labagent/"
  }

  provisioner "shell" {
    execute_command = "echo '${var.admin_password}' | sudo -S -E bash '{{ .Path }}'"
    script          = "${path.root}/provision.sh"
  }

  provisioner "shell" {
    execute_command = "echo '${var.admin_password}' | sudo -S -E bash '{{ .Path }}'"
    script          = "${path.root}/cleanup.sh"
  }
}
