variable "environment" {
  type    = string
  default = "dev"
  validation {
    condition     = contains(["dev", "prod"], var.environment)
    error_message = "Use dev or prod."
  }
}

variable "replicas" {
  type    = number
  default = 1
  validation {
    condition     = var.environment == "prod" ? var.replicas >= 2 : var.replicas >= 1
    error_message = "Run at least one replica, and two in prod."
  }
}

variable "subnets" {
  type    = map(string)
  default = {}
  validation {
    condition     = length(var.subnets) <= 2
    error_message = "Use at most two subnets."
  }
}

resource "terraform_data" "replica" {
  count = var.replicas
}

resource "terraform_data" "attachment" {
  for_each = var.subnets
  input    = each.value
}
