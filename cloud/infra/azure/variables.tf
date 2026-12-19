variable "name" {
  description = "Resource name prefix: lowercase letters and digits, 3-11 characters."
  type        = string
  default     = "niceday"
  validation {
    condition     = can(regex("^[a-z][a-z0-9]{2,10}$", var.name))
    error_message = "name: 3-11 lowercase letters or digits, starting with a letter."
  }
}

variable "location" {
  description = "Azure region, e.g. eastus2 or westeurope."
  type        = string
  default     = "eastus2"
}

variable "resource_group_name" {
  description = "Resource group to create."
  type        = string
  default     = "niceday-cloud"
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

variable "image_repository" {
  description = "Container image repository (public, multi-arch)."
  type        = string
  default     = "ghcr.io/jasonmimick/niceday-cloud"
}
