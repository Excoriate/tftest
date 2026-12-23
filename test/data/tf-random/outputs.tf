output "is_enabled" {
  value       = local.is_enabled
  description = "The input flag echoed by the fixture."
}

output "tags_set" {
  value       = var.tags
  description = "The input tags echoed by the fixture."
}

output "random_id" {
  value       = random_id.this
  description = "The random id generated."
}

output "random_password" {
  value       = random_password.this.result
  sensitive   = true
  description = "The generated password."
}

output "random_string" {
  value       = random_string.this.result
  description = "The generated string."
}

output "random_uuid" {
  value       = random_uuid.this
  description = "The random uuid generated."
}
