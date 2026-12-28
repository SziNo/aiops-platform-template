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

# The AIOps dashboard: the analyzer's diagnoses (from its log lines in Loki), the general alerts firing, and the RED
# series per service. Grafana's sidecar loads dashboards labelled grafana_dashboard=1 from every namespace (the
# observability module's searchNamespace: ALL), so it lives here, with the layer it belongs to.
resource "kubernetes_config_map_v1" "dashboard" {
  metadata {
    name      = "grafana-dashboard-aiops"
    namespace = kubernetes_namespace_v1.this.metadata[0].name
    labels = {
      grafana_dashboard = "1"
    }
  }

  data = {
    "aiops-overview.json" = file("${path.module}/dashboards/aiops-overview.json")
  }
}
