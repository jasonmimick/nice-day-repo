resource "aws_lb" "this" {
  name_prefix                = "nd-"
  load_balancer_type         = "application"
  internal                   = !local.has_domain
  subnets                    = local.has_domain ? aws_subnet.public[*].id : aws_subnet.private[*].id
  security_groups            = [aws_security_group.alb.id]
  drop_invalid_header_fields = true
  desync_mitigation_mode     = "strictest"
  idle_timeout               = 60
}

resource "aws_lb_target_group" "role" {
  for_each             = toset(["api", "ingest"])
  name_prefix          = each.key == "api" ? "api-" : "ing-"
  vpc_id               = aws_vpc.this.id
  target_type          = "ip"
  protocol             = "HTTP"
  port                 = 8080
  deregistration_delay = 20
  health_check {
    path              = "/healthz"
    interval          = 15
    healthy_threshold = 2
  }
  lifecycle { create_before_destroy = true }
}

# No domain: internal HTTP listener, reachable only inside the VPC (CloudFront
# VPC origin). Ingest is the same host, path /v1/*.
resource "aws_lb_listener" "http" {
  count             = local.has_domain ? 0 : 1
  load_balancer_arn = aws_lb.this.arn
  protocol          = "HTTP"
  port              = 80
  default_action {
    type             = "forward"
    target_group_arn = aws_lb_target_group.role["api"].arn
  }
}

resource "aws_lb_listener_rule" "http_ingest" {
  count        = local.has_domain ? 0 : 1
  listener_arn = aws_lb_listener.http[0].arn
  priority     = 10
  condition {
    path_pattern { values = ["/v1/*"] }
  }
  action {
    type             = "forward"
    target_group_arn = aws_lb_target_group.role["ingest"].arn
  }
}

resource "aws_acm_certificate" "this" {
  count                     = local.has_domain ? 1 : 0
  domain_name               = var.domain_name
  subject_alternative_names = ["ingest.${var.domain_name}"]
  validation_method         = "DNS"
  lifecycle { create_before_destroy = true }
}

resource "aws_route53_record" "validation" {
  for_each = local.has_zone ? { for o in aws_acm_certificate.this[0].domain_validation_options : o.domain_name => o } : {}
  zone_id  = var.hosted_zone_id
  name     = each.value.resource_record_name
  type     = each.value.resource_record_type
  records  = [each.value.resource_record_value]
  ttl      = 300
}

resource "aws_acm_certificate_validation" "this" {
  count                   = local.has_domain ? 1 : 0
  certificate_arn         = aws_acm_certificate.this[0].arn
  validation_record_fqdns = local.has_zone ? [for r in aws_route53_record.validation : r.fqdn] : null
}

resource "aws_lb_listener" "https" {
  count             = local.has_domain ? 1 : 0
  load_balancer_arn = aws_lb.this.arn
  protocol          = "HTTPS"
  port              = 443
  ssl_policy        = "ELBSecurityPolicy-TLS13-1-2-2021-06"
  certificate_arn   = aws_acm_certificate_validation.this[0].certificate_arn
  default_action {
    type             = "forward"
    target_group_arn = aws_lb_target_group.role["api"].arn
  }
}

resource "aws_lb_listener" "redirect" {
  count             = local.has_domain ? 1 : 0
  load_balancer_arn = aws_lb.this.arn
  protocol          = "HTTP"
  port              = 80
  default_action {
    type = "redirect"
    redirect {
      protocol    = "HTTPS"
      port        = "443"
      status_code = "HTTP_301"
    }
  }
}

# The ingest host serves only /v1/* and /healthz.
resource "aws_lb_listener_rule" "ingest_host" {
  count        = local.has_domain ? 1 : 0
  listener_arn = aws_lb_listener.https[0].arn
  priority     = 10
  condition {
    host_header { values = ["ingest.${var.domain_name}"] }
  }
  condition {
    path_pattern { values = ["/v1/*", "/healthz"] }
  }
  action {
    type             = "forward"
    target_group_arn = aws_lb_target_group.role["ingest"].arn
  }
}

resource "aws_lb_listener_rule" "ingest_deny" {
  count        = local.has_domain ? 1 : 0
  listener_arn = aws_lb_listener.https[0].arn
  priority     = 20
  condition {
    host_header { values = ["ingest.${var.domain_name}"] }
  }
  action {
    type = "fixed-response"
    fixed_response {
      status_code  = "404"
      content_type = "text/plain"
      message_body = "not found"
    }
  }
}

resource "aws_route53_record" "host" {
  for_each = local.has_zone ? toset([var.domain_name, "ingest.${var.domain_name}"]) : toset([])
  zone_id  = var.hosted_zone_id
  name     = each.key
  type     = "A"
  alias {
    name                   = aws_lb.this.dns_name
    zone_id                = aws_lb.this.zone_id
    evaluate_target_health = false
  }
}

# CloudFront when there is no domain (D-25): VPC origin to the internal ALB.
resource "aws_cloudfront_vpc_origin" "alb" {
  count = local.has_domain ? 0 : 1
  vpc_origin_endpoint_config {
    name                   = "${var.name}-alb"
    arn                    = aws_lb.this.arn
    http_port              = 80
    https_port             = 443
    origin_protocol_policy = "http-only"
    origin_ssl_protocols {
      items    = ["TLSv1.2"]
      quantity = 1
    }
  }
}

# Overwrites any client-sent value with the real viewer IP for WAF and app limits.
resource "aws_cloudfront_function" "viewer_ip" {
  count   = local.has_domain ? 0 : 1
  name    = "${var.name}-viewer-ip"
  runtime = "cloudfront-js-2.0"
  comment = "Set X-Niceday-Viewer-Ip"
  publish = true
  code    = <<-JS
    function handler(event) {
      var r = event.request;
      r.headers['x-niceday-viewer-ip'] = { value: event.viewer.ip };
      return r;
    }
  JS
}

resource "aws_cloudfront_distribution" "this" {
  count           = local.has_domain ? 0 : 1
  enabled         = true
  comment         = "Nice Day Cloud ${var.name}"
  http_version    = "http2and3"
  price_class     = "PriceClass_100"
  is_ipv6_enabled = true

  origin {
    origin_id   = "alb"
    domain_name = aws_lb.this.dns_name
    vpc_origin_config {
      vpc_origin_id            = aws_cloudfront_vpc_origin.alb[0].id
      origin_read_timeout      = 60
      origin_keepalive_timeout = 5
    }
  }

  default_cache_behavior {
    target_origin_id           = "alb"
    viewer_protocol_policy     = "https-only"
    allowed_methods            = ["GET", "HEAD", "OPTIONS", "PUT", "POST", "PATCH", "DELETE"]
    cached_methods             = ["GET", "HEAD"]
    compress                   = true
    cache_policy_id            = "4135ea2d-6df8-44a3-9df3-4b5a84be39ad" # Managed-CachingDisabled
    origin_request_policy_id   = "b689b0a8-53d0-40ab-baf2-68738e2966ac" # Managed-AllViewerExceptHostHeader
    response_headers_policy_id = "67f7725c-6f97-4210-82d7-5512b31e9d03" # Managed-SecurityHeadersPolicy
    function_association {
      event_type   = "viewer-request"
      function_arn = aws_cloudfront_function.viewer_ip[0].arn
    }
  }

  restrictions {
    geo_restriction { restriction_type = "none" }
  }
  viewer_certificate { cloudfront_default_certificate = true }
}

resource "aws_wafv2_web_acl" "alb" {
  name  = "${var.name}-alb"
  scope = "REGIONAL"
  default_action {
    allow {}
  }
  visibility_config {
    cloudwatch_metrics_enabled = true
    sampled_requests_enabled   = true
    metric_name                = "${var.name}-waf"
  }

  # Console and auth paths: 2,000 requests / 5 min per client IP. Node
  # protocol (/v1/*): 50,000, since whole fleets share one NAT address.
  dynamic "rule" {
    for_each = { "rate-per-ip" = { priority = 0, limit = 2000, ingest = false }, "rate-per-ip-ingest" = { priority = 4, limit = 50000, ingest = true } }
    content {
      name     = rule.key
      priority = rule.value.priority
      action {
        block {}
      }
      statement {
        rate_based_statement {
          limit                 = rule.value.limit
          evaluation_window_sec = 300
          aggregate_key_type    = local.has_domain ? "IP" : "FORWARDED_IP"
          dynamic "forwarded_ip_config" {
            for_each = local.has_domain ? [] : [1]
            content {
              header_name       = "X-Niceday-Viewer-Ip"
              fallback_behavior = "NO_MATCH"
            }
          }
          scope_down_statement {
            dynamic "byte_match_statement" {
              for_each = rule.value.ingest ? [1] : []
              content {
                positional_constraint = "STARTS_WITH"
                search_string         = "/v1/"
                field_to_match {
                  uri_path {}
                }
                text_transformation {
                  priority = 0
                  type     = "NONE"
                }
              }
            }
            dynamic "not_statement" {
              for_each = rule.value.ingest ? [] : [1]
              content {
                statement {
                  byte_match_statement {
                    positional_constraint = "STARTS_WITH"
                    search_string         = "/v1/"
                    field_to_match {
                      uri_path {}
                    }
                    text_transformation {
                      priority = 0
                      type     = "NONE"
                    }
                  }
                }
              }
            }
          }
        }
      }
      visibility_config {
        cloudwatch_metrics_enabled = true
        sampled_requests_enabled   = true
        metric_name                = rule.key
      }
    }
  }

  rule {
    name     = "ip-reputation"
    priority = 1
    override_action {
      none {}
    }
    statement {
      managed_rule_group_statement {
        vendor_name = "AWS"
        name        = "AWSManagedRulesAmazonIpReputationList"
      }
    }
    visibility_config {
      cloudwatch_metrics_enabled = true
      sampled_requests_enabled   = true
      metric_name                = "ip-reputation"
    }
  }

  rule {
    name     = "common"
    priority = 2
    override_action {
      none {}
    }
    statement {
      managed_rule_group_statement {
        vendor_name = "AWS"
        name        = "AWSManagedRulesCommonRuleSet"
        # Node reports are JSON bodies up to 4 MiB (the app enforces the limit)
        # and carry file paths, which the LFI body rule mistakes for attacks.
        dynamic "rule_action_override" {
          for_each = ["SizeRestrictions_BODY", "GenericLFI_BODY"]
          content {
            name = rule_action_override.value
            action_to_use {
              count {}
            }
          }
        }
      }
    }
    visibility_config {
      cloudwatch_metrics_enabled = true
      sampled_requests_enabled   = true
      metric_name                = "common"
    }
  }

  rule {
    name     = "known-bad-inputs"
    priority = 3
    override_action {
      none {}
    }
    statement {
      managed_rule_group_statement {
        vendor_name = "AWS"
        name        = "AWSManagedRulesKnownBadInputsRuleSet"
      }
    }
    visibility_config {
      cloudwatch_metrics_enabled = true
      sampled_requests_enabled   = true
      metric_name                = "known-bad-inputs"
    }
  }
}

resource "aws_wafv2_web_acl_association" "alb" {
  resource_arn = aws_lb.this.arn
  web_acl_arn  = aws_wafv2_web_acl.alb.arn
}
