# ==========================================================================================
# The AIOps layer (phase P4): traces with no change in the app, metrics made from them, general alerts per service.
# Everything here exists only with enable_aiops = true (the root's aiops.tf), on top of the observability stack.
#
#   main.tf     the namespace, the in-cluster addresses
#   tempo.tf    Tempo: the trace store; its metrics-generator writes request, error and latency metrics
#               per service (span metrics) and who calls whom (the service graph) into Prometheus
#   beyla.tf    Beyla: eBPF on every app node, traces of every HTTP / gRPC / SQL / Redis call, no change in the app
#   grafana.tf  Tempo as a Grafana data source, the AIOps dashboard (alerts, diagnoses, RED per service)
#   alerts.tf   the general alerts per service, on the span metrics (a local chart: the PrometheusRule CRD
#               comes with kube-prometheus-stack, in the same apply)
#   analyzer.tf the analyzer (phase P4b): its webhook token, read-only rights, Bedrock role, Deployment and Service.
#               Only with settings.analyzer_image set. Alertmanager's route to it: the root's aiops.tf.
# ==========================================================================================

locals {
  namespace = "aiops"

  # In-cluster addresses. Tempo's Service is named after its release (tempo.tf).
  tempo_service = "tempo.${local.namespace}.svc.cluster.local"
  otlp_http     = "http://${local.tempo_service}:4318"
  tempo_query   = "http://${local.tempo_service}:3200"
  analyzer      = var.settings.analyzer_image != ""
  # kube-prometheus-stack's Prometheus Service: <release>-prometheus (observability/prometheus.tf); Loki's: loki
  prometheus       = "http://kube-prometheus-stack-prometheus.${var.monitoring_namespace}.svc.cluster.local:9090"
  prometheus_write = "${local.prometheus}/api/v1/write"
  loki             = "http://loki.${var.monitoring_namespace}.svc.cluster.local:3100"
}

resource "kubernetes_namespace_v1" "this" {
  metadata {
    name = local.namespace
    # No gateway-access label: nothing here is published through the public Gateway (traces: Grafana)
  }
}
