variable "name" {
  description = "Stack name; prefixes every resource. Lowercase letters, digits, hyphens."
  type        = string
  default     = "niceday"
  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{1,30}$", var.name))
    error_message = "name: 2-31 lowercase letters, digits or hyphens, starting with a letter."
  }
}

variable "admin_email" {
  description = "Owner account created at first setup; also receives alarm emails."
  type        = string
  validation {
    condition     = can(regex("^[^@\\s]+@[^@\\s]+\\.[^@\\s]+$", var.admin_email))
    error_message = "admin_email must be an email address."
  }
}

variable "size" {
  description = "small (~200 nodes), medium (~2,000), large (~20,000)."
  type        = string
  default     = "small"
  validation {
    condition     = contains(["small", "medium", "large"], var.size)
    error_message = "size must be small, medium or large."
  }
}

variable "domain_name" {
  description = "Optional. Console at https://domain_name, nodes at https://ingest.domain_name. Empty: CloudFront hostname."
  type        = string
  default     = ""
}

variable "hosted_zone_id" {
  description = "Optional Route 53 zone for domain_name (creates validation and alias records)."
  type        = string
  default     = ""
}

variable "image_tag" {
  description = "Image tag to run."
  type        = string
  default     = "latest"
}

variable "image_repository" {
  description = "Container image repository (public, multi-arch)."
  type        = string
  default     = "ghcr.io/jasonmimick/niceday-cloud"
}

variable "deletion_protection" {
  description = "RDS deletion protection. A final snapshot is taken on destroy either way."
  type        = bool
  default     = true
}

variable "vpc_cidr" {
  description = "VPC CIDR (a /16)."
  type        = string
  default     = "10.40.0.0/16"
}
