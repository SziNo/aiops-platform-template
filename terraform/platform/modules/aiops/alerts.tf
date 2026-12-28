# ==========================================================================================
# The general alerts per service, on Tempo's span metrics: one PrometheusRule from the local chart charts/aiops-alerts.
# A local chart, not kubernetes_manifest: the PrometheusRule CRD comes with kube-prometheus-stack in the same apply
# (the same reason as karpenter-nodes). Prometheus picks up the rules of every namespace (ruleSelectorNilUsesHelmValues).
# Chart changes: the hash of its files goes into the values (chartHash), like karpenter-nodes and gitops-apps.
# ==========================================================================================

locals {
  alerts_chart_dir  = "${path.module}/charts/aiops-alerts"
  alerts_chart_hash = sha1(join("", [for f in fileset(local.alerts_chart_dir, "**") : filesha1("${local.alerts_chart_dir}/${f}")]))
}

resource "helm_release" "alerts" {
  name      = "aiops-alerts"
  chart     = local.alerts_chart_dir
  namespace = kubernetes_namespace_v1.this.metadata[0].name

  values = [yamlencode({
    chartHash            = local.alerts_chart_hash # only to trigger an upgrade
    errorRatio           = var.settings.alerts.error_ratio
    latencyP95Seconds    = var.settings.alerts.latency_p95_seconds
    latencyJump          = var.settings.alerts.latency_jump
    minRequestsPerSecond = var.settings.alerts.min_requests_per_second
    forDuration          = var.settings.alerts.for_duration
  })]
}
