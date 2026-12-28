# ==========================================================================================
# Tempo as a Grafana data source. Grafana's sidecar loads every ConfigMap labelled grafana_datasource=1 in its
# own namespace (kube-prometheus-stack's default), so nothing in the observability module changes.
# A list in extra_values would not do: it would replace the module's additionalDataSources (Loki) instead of adding.
# ==========================================================================================

resource "kubernetes_config_map_v1" "tempo_datasource" {
  metadata {
    name      = "grafana-datasource-tempo"
    namespace = var.monitoring_namespace
    labels = {
      grafana_datasource = "1"
    }
  }

  data = {
    "tempo.yaml" = yamlencode({
      apiVersion = 1
      datasources = [{
        name   = "Tempo"
        type   = "tempo"
        uid    = "tempo"
        url    = local.tempo_query
        access = "proxy"
        jsonData = {
          # The service graph and the RED view from the span metrics in Prometheus (kube-prometheus-stack's uid)
          serviceMap = { datasourceUid = "prometheus" }
          nodeGraph  = { enabled = true }
        }
      }]
    })
  }
}
