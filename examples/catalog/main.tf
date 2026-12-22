locals {
  stages = ["dev", "prod"]
}

variable "stage" {
  type    = string
  default = "dev"
  validation {
    condition     = contains(local.stages, var.stage)
    error_message = "Use dev or prod."
  }
}

variable "replicas" {
  type    = number
  default = 1
  validation {
    condition     = var.replicas >= 1 && var.replicas <= 5
    error_message = "Choose 1 to 5 replicas."
  }
}

variable "labels" {
  type    = list(string)
  default = ["app"]
  validation {
    condition     = alltrue([for k in var.labels : length(regexall("^[a-z]+$", k)) > 0])
    error_message = "Use lowercase labels."
  }
}

variable "service" {
  type    = object({ enabled = bool, port = optional(number, 443) })
  default = { enabled = true }
  validation {
    condition     = !var.service.enabled || var.service.port > 0
    error_message = "An enabled service needs a positive port."
  }
}
