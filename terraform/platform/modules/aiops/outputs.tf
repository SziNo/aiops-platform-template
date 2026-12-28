output "namespace" {
  description = "The namespace of the AIOps layer."
  value       = kubernetes_namespace_v1.this.metadata[0].name
}

output "otlp_endpoint" {
  description = "Where an app with the OpenTelemetry SDK sends its traces (OTEL_EXPORTER_OTLP_ENDPOINT, OTLP over HTTP)."
  value       = local.otlp_http
}
