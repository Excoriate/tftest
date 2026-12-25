variable "name" {
  type = string

  validation {
    condition     = length(var.name) >= 3
    error_message = "Use at least three characters."
  }
}

variable "environment" {
  type    = string
  default = "dev"
}

variable "replicas" {
  type = number

  validation {
    condition     = var.environment != "prod" || var.replicas >= 2
    error_message = "Production needs two replicas."
  }
}

variable "code" {
  type = string

  validation {
    condition     = can(regex("^[a-z]{1,8}$", var.code))
    error_message = "Use one to eight lowercase letters."
  }
}
