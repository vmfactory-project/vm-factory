# Builder « windows » : installe Windows Server ou Windows 11 automatiquement dans QEMU/KVM, puis le généralise (sysprep).
# Matériel de construction = matériel que le lanceur déclarera : disque SATA, carte e1000e, BIOS.
#   -> Windows démarre dans VirtualBox et VMware sans pilote supplémentaire (SATA et e1000e sont natifs).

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
variable "admin_user"     { type = string }
variable "admin_password" {
  type      = string
  sensitive = true
}
variable "nic_model" {
  type    = string
  default = "e1000e"
}
# --- propres à ce builder ([build] de template.toml)
variable "image_index" {
  type    = string
  default = "2"
}
variable "product_key" {
  type    = string
  default = ""
}
variable "windows_kind" {
  type    = string
  default = "server" # server | client
}

locals {
  # Un template peut fournir son propre autounattend.xml.tpl ; sinon celui du builder est utilisé.
  unattend_tpl = fileexists("${var.template_dir}/autounattend.xml.tpl") ? "${var.template_dir}/autounattend.xml.tpl" : "${path.root}/autounattend.xml.tpl"
}

source "qemu" "windows" {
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

  # Windows 11 24H2 exige SSE4.2/POPCNT : on expose toutes les instructions du processeur hôte.
  # Horloge matérielle en heure locale (convention Windows).
  qemuargs = [
    ["-cpu", "max"],
    ["-rtc", "base=localtime"],
  ]

  # Fichier de réponses sur un 2e CD : l'installeur Windows le trouve tout seul
  cd_label = "UNATTEND"
  cd_content = {
    "autounattend.xml" = templatefile(local.unattend_tpl, {
      kind        = var.windows_kind
      image_index = var.image_index
      product_key = var.product_key
      user        = var.admin_user
      password    = var.admin_password
    })
  }

  # « Press any key to boot from CD or DVD… » : on appuie plusieurs fois
  boot_wait    = "2s"
  boot_command = ["<spacebar><wait2><spacebar><wait2><spacebar><wait2><spacebar><wait2><spacebar><wait2><spacebar>"]

  communicator   = "winrm"
  winrm_username = var.admin_user
  winrm_password = var.admin_password
  winrm_timeout  = "3h"
  winrm_use_ssl  = false
  winrm_insecure = true

  # Fin de fabrication = sysprep : chaque clone aura son propre identifiant (SID), nom, etc.
  shutdown_command = "C:\\Windows\\System32\\Sysprep\\sysprep.exe /generalize /oobe /shutdown /quiet /unattend:C:\\Windows\\Temp\\sysprep-unattend.xml"
  shutdown_timeout = "45m"
}

build {
  sources = ["source.qemu.windows"]

  provisioner "file" {
    source      = "${var.agents_dir}/windows/lab-init.ps1"
    destination = "C:/Windows/Temp/lab-init.ps1"
  }

  provisioner "file" {
    content     = templatefile("${path.root}/sysprep-unattend.xml.tpl", { password = var.admin_password })
    destination = "C:/Windows/Temp/sysprep-unattend.xml"
  }

  # Contrôle : sysprep.exe doit exister (constaté absent au build du 23/10/2026)
  provisioner "powershell" {
    inline = [
      "if (-not (Test-Path 'C:\\Windows\\System32\\Sysprep\\sysprep.exe')) { Write-Host 'ERREUR : sysprep.exe ABSENT (avant installation)'; exit 1 }",
      "Write-Host 'OK : sysprep.exe present (avant installation)'"
    ]
  }

  # Outils invités VMware / VirtualBox (facultatifs, voir tools/guest-tools/README.txt)
  provisioner "file" {
    source      = "${var.agents_dir}/../tools/guest-tools/"
    destination = "C:/LabTools/"
  }

  provisioner "powershell" {
    script = "${var.agents_dir}/windows/install-agent.ps1"
  }

  provisioner "powershell" {
    script = "${path.root}/cleanup.ps1"
  }

  # Contrôle : sysprep.exe doit exister (constaté absent au build du 23/10/2026)
  provisioner "powershell" {
    inline = [
      "if (-not (Test-Path 'C:\\Windows\\System32\\Sysprep\\sysprep.exe')) { Write-Host 'ERREUR : sysprep.exe ABSENT (apres nettoyage)'; exit 1 }",
      "Write-Host 'OK : sysprep.exe present (apres nettoyage)'"
    ]
  }
}
