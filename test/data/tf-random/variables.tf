variable "is_enabled" {
  type        = bool
  description = "Flag echoed for tests. This fixture always plans its resources."
  default     = true
}

variable "tags" {
  type        = map(string)
  description = "Tags echoed for tests; random resources do not support tags."
  default     = {}
}

variable "random_length_string" {
  type        = number
  description = "The length of the random string to generate."
  default     = 8
}

variable "random_special_characters" {
  type        = bool
  description = "Whether to include special characters in the random string."
  default     = true
}

variable "random_length_password" {
  type        = number
  description = "The length of the random password to generate."
  default     = 16
}
