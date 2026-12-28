# ==========================================================================================
# Beyla: eBPF instrumentation, a DaemonSet on every app node. It sees the HTTP, gRPC, SQL, Redis, Kafka ... calls
# of every process in the kernel, in any language, and sends them to Tempo as spans: the app changes nothing.
# It does not see what happens inside a process (a function, a cache lookup in memory): an app that wants that
# uses the OpenTelemetry SDK, sends to Tempo itself, and carries the pod label aiops.platform/tracing=sdk so Beyla
# leaves it alone (no doubled spans). Static values: values/beyla.yaml.
# ==========================================================================================

resource "helm_release" "beyla" {
  name       = "beyla"
  repository = "https://grafana.github.io/helm-charts"
  chart      = "beyla"
  version    = var.settings.beyla_chart_version
  namespace  = kubernetes_namespace_v1.this.metadata[0].name

  values = [
    file("${path.module}/values/beyla.yaml"),
    yamlencode({ config = { data = { otel_traces_export = { endpoint = local.otlp_http, protocol = "http/protobuf" } } } }),
  ]

  depends_on = [helm_release.tempo] # its first spans go to Tempo
}
