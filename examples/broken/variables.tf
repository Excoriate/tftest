variable "name" {
  type = string
  validation {
    condition     = can(regex("[", var.name))
    error_message = "Use lowercase letters."
  }
}
