variable "settings" {
  description = "Chart versions, trace retention, Tempo's volume and the general alerts' thresholds (the root's var.aiops)."
  type = object({
    tempo_chart_version   = string
    beyla_chart_version   = string
    trace_retention_hours = number
    tempo_volume_gi       = number
    alerts = object({
      error_ratio             = number
      latency_p95_seconds     = number
      latency_jump            = number
      min_requests_per_second = number
      for_duration            = string
    })
  })
}

variable "monitoring_namespace" {
  description = "The observability stack's namespace (module.observability): Grafana's data source for Tempo goes there."
  type        = string
}
