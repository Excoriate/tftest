variable "replicas" {
  type    = number
  default = 0

  validation {
    condition     = var.replicas >= 1
    error_message = "Use at least one replica."
  }
}
