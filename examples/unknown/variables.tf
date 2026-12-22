locals {
  pattern = "^[a-z]+$"
}

variable "name" {
  type = string
  validation {
    condition     = can(regex(local.pattern, var.name))
    error_message = "Use lowercase letters."
  }
}
