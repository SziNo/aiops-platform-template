output "namespace" {
  description = "The namespace of the AIOps layer."
  value       = kubernetes_namespace_v1.this.metadata[0].name
}

output "otlp_endpoint" {
  description = "Where an app with the OpenTelemetry SDK sends its traces (OTEL_EXPORTER_OTLP_ENDPOINT, OTLP over HTTP)."
  value       = local.otlp_http
}

output "analyzer_recent_command" {
  description = "How to read the notifications the analyzer received (null without an analyzer)."
  value       = local.analyzer ? "kubectl -n ${local.namespace} port-forward svc/${local.analyzer_name} 8080 & curl -s -H \"Authorization: Bearer $(kubectl -n ${local.namespace} get secret ${local.analyzer_name}-webhook -o jsonpath='{.data.token}' | base64 -d)\" localhost:8080/recent" : null
}
