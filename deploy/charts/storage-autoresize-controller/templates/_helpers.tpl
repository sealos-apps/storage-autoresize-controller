{{- define "resize.labels" -}}
{{- dict "app.kubernetes.io/name" "storage-autoresize-controller" "resize.sealos.io/installation" (sha256sum .Release.Namespace | trunc 12) | toJson -}}
{{- end -}}

{{- define "resize.metadata" -}}
{{- $root := .root -}}
{{- $a := dict "meta.helm.sh/release-name" $root.Release.Name "meta.helm.sh/release-namespace" $root.Release.Namespace -}}
{{- if or $root.Values.protectedResources (eq .kind "ConfigMap") -}}{{- $_ := set $a "helm.sh/resource-policy" "keep" -}}{{- end -}}
{{- $labels := include "resize.labels" $root | fromJson -}}
{{- $_ := set $labels "app.kubernetes.io/managed-by" "Helm" -}}
{{- $m := dict "name" .name "labels" $labels "annotations" $a -}}
{{- if .namespace -}}{{- $_ := set $m "namespace" .namespace -}}{{- end -}}
{{- $m | toJson -}}
{{- end -}}

{{- define "resize.config" -}}
{{- $c := deepCopy .Values.controller -}}
{{- $ns := default .Release.Namespace $c.leaderNamespace -}}
{{- if ne $ns .Release.Namespace -}}{{- fail "controller.leaderNamespace must match release namespace" -}}{{- end -}}
{{- $_ := set $c "leaderNamespace" $ns -}}
{{- $mode := default (ternary "prometheus" "kubelet" (ne $c.metricsURL "")) $c.metricsSource -}}
{{- $_ := set $c "metricsSource" $mode -}}
{{- if eq $mode "kubelet" -}}
  {{- range $key := list "metricsCAFile" "metricsTokenFile" "metricsSecret" -}}{{- $_ := unset $c $key -}}{{- end -}}
  {{- $_ := set $c "metricsURL" "" -}}{{- $_ := set $c "metricsSelector" "" -}}{{- $_ := set $c "singleCluster" false -}}
  {{- if $c.kubeletCAConfigMap -}}{{- $_ := set $c "kubeletCAFile" "/etc/kubelet-ca/ca.crt" -}}{{- end -}}
{{- else if eq $mode "prometheus" -}}
  {{- $_ := required "prometheus source requires controller.metricsURL" $c.metricsURL -}}
  {{- $_ := unset $c "kubeletCAFile" -}}{{- $_ := unset $c "kubeletCAConfigMap" -}}
  {{- $_ := set $c "metricsSelector" (default "job=\"kubelet\",metrics_path=\"/metrics\"" $c.metricsSelector) -}}
{{- else -}}{{- fail "controller.metricsSource must be kubelet or prometheus" -}}{{- end -}}
{{- $c | toJson -}}
{{- end -}}
