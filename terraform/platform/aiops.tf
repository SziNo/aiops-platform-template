# ==========================================================================================
# The AIOps layer (phase P4): this template's own addition to the platform, in its own file of this root, so a merge
# of the upstream template (eks-platform-template) touches it nowhere. Its module: modules/aiops.
# Two lines elsewhere in this root use it: main.tf passes local.aiops_observability_values to the observability
# module, and local.aiops_denied_namespaces to the GitOps module.
# ==========================================================================================

variable "enable_aiops" {
  description = "true = the AIOps layer in the aiops namespace: Tempo (traces, and metrics made from them), Beyla (traces with no change in the app), general alerts per service. Needs enable_observability = true."
  type        = bool

  validation {
    condition     = !var.enable_aiops || var.enable_observability
    error_message = "enable_aiops needs enable_observability = true: Tempo writes its metrics into that Prometheus, the alerts run there, Grafana shows the traces."
  }
}

variable "aiops" {
  description = "Chart versions, trace retention, Tempo's volume and the thresholds of the general alerts (used only if enable_aiops = true)."
  type = object({
    tempo_chart_version   = string
    beyla_chart_version   = string
    trace_retention_hours = number
    tempo_volume_gi       = number
    alerts = object({
      error_ratio             = number # the share of failing requests that alerts (0.05 = 5 %)
      latency_p95_seconds     = number # the p95 latency floor: slower than this ...
      latency_jump            = number # ... AND this many times the service's own last hour
      min_requests_per_second = number # quieter services never alert (one failure out of three requests is no incident)
      for_duration            = string # how long it must last, e.g. "5m"
    })
  })

  validation {
    condition     = var.aiops.trace_retention_hours >= 1 && var.aiops.tempo_volume_gi >= 5
    error_message = "aiops: trace_retention_hours must be at least 1, tempo_volume_gi at least 5."
  }

  validation {
    condition     = var.aiops.alerts.error_ratio > 0 && var.aiops.alerts.error_ratio < 1 && var.aiops.alerts.latency_jump > 1
    error_message = "aiops.alerts: error_ratio must be between 0 and 1 (0.05 = 5 %), latency_jump above 1."
  }

  validation {
    condition     = can(regex("^[0-9]+[smh]$", var.aiops.alerts.for_duration))
    error_message = "aiops.alerts.for_duration must be a duration like 5m, 30s or 1h."
  }
}

locals {
  # Prometheus' remote-write receiver: Tempo's metrics-generator writes the span metrics and the service graph into it
  aiops_observability_values = var.enable_aiops ? [yamlencode({
    prometheus = { prometheusSpec = { enableRemoteWriteReceiver = true } }
  })] : []

  # No application may deploy into the AIOps layer's namespace (the GitOps module's deny list)
  aiops_denied_namespaces = var.enable_aiops ? ["aiops"] : []
}

module "aiops" {
  source = "./modules/aiops"
  count  = var.enable_aiops ? 1 : 0

  settings = var.aiops
  # one(): null when observability is off; then this module has no instance either (the validation above)
  monitoring_namespace = one(module.observability[*].namespace)

  # Tempo, Beyla and the alerts run on Karpenter nodes, write into Prometheus and need its CRDs (PrometheusRule).
  # On destroy this module goes first: Tempo's volume is deleted while the EBS CSI driver still runs.
  depends_on = [module.observability]
}

output "aiops_otlp_endpoint" {
  description = "Where an app with the OpenTelemetry SDK sends its traces: OTEL_EXPORTER_OTLP_ENDPOINT (OTLP over HTTP). Apps without the SDK need nothing: Beyla traces them."
  value       = var.enable_aiops ? module.aiops[0].otlp_endpoint : null
}
