variable "project" {
  description = "GCP project id (billing enabled)."
  type        = string
}

variable "region" {
  description = "Region for every resource, e.g. us-central1 or europe-west1."
  type        = string
  default     = "us-central1"
}

variable "name" {
  description = "Prefix for every resource. Lowercase letters, digits, hyphens."
  type        = string
  default     = "niceday"
  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{1,20}$", var.name))
    error_message = "name: 2-21 lowercase letters, digits or hyphens, starting with a letter."
  }
}

variable "admin_email" {
  description = "Owner account created at first setup."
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

variable "image_tag" {
  description = "Image tag to run."
  type        = string
  default     = "latest"
}

variable "upstream_image" {
  description = "Image path on ghcr.io, pulled through an Artifact Registry remote repository."
  type        = string
  default     = "jasonmimick/niceday-cloud"
}

variable "deletion_protection" {
  description = "Cloud SQL and Cloud Run deletion protection."
  type        = bool
  default     = true
}
