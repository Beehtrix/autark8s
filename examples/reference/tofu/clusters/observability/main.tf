# The observability cluster. Run it through autark8s-tofu, which supplies
# state encryption, the state bucket's credentials, a short-lived Talos client
# certificate and the build folder on tmpfs.

variable "talos_client" {
  description = "Short-lived Talos client certificate from autark8s-talosconfig --print-client-json."
  type = object({
    ca_certificate     = string
    client_certificate = string
    client_key         = string
  })
  ephemeral = true
}

variable "build_dir" {
  description = "Folder on tmpfs for config ISOs ($XDG_RUNTIME_DIR/autark8s/observability/build)."
  type        = string
}

module "cluster" {
  source       = "oci://ghcr.io/a-h-i/autark8s/tofu//cluster?digest=sha256:78393f49939a1675c7b38605a10593a2a7d9bb046a2f52643587763720c36d11"
  project_dir  = "${path.module}/../../.."
  cluster      = local.cluster
  talos_client = var.talos_client
  vm_ids       = merge([for h in module.host : h.vm_ids]...)
}

module "host" {
  source   = "oci://ghcr.io/a-h-i/autark8s/tofu//cluster-host?digest=sha256:78393f49939a1675c7b38605a10593a2a7d9bb046a2f52643587763720c36d11"
  for_each = module.cluster.hosts
  providers = {
    libvirt = libvirt.host[each.key]
  }

  cluster         = module.cluster.cluster
  host            = each.value
  vms             = module.cluster.vms
  machine_configs = module.cluster.machine_configs
  factory_iso_url = module.cluster.factory_iso_url
  build_dir       = var.build_dir
}
