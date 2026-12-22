variable "name" {
  type    = string
  default = "demo"

  validation {
    condition     = length(var.name) >= 4 && length(var.name) <= 8
    error_message = "Use 4 to 8 characters."
  }

  validation {
    condition     = can(regex("^[a-z]+$", var.name))
    error_message = "Use lowercase letters."
  }
}

output "name" {
  value = var.name
}
