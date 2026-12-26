{{- define "cactus.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 40 | trimSuffix "-" -}}
{{- end -}}

{{- define "cactus.fullname" -}}
{{- if .Values.fullnameOverride -}}
{{- .Values.fullnameOverride | trunc 40 | trimSuffix "-" -}}
{{- else -}}
{{- $n := default .Chart.Name .Values.nameOverride -}}
{{- if contains $n .Release.Name -}}
{{- .Release.Name | trunc 40 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name $n | trunc 40 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/* selector labels: dict "root" . "component" "api" */}}
{{- define "cactus.selector" -}}
app.kubernetes.io/name: {{ include "cactus.name" .root }}
app.kubernetes.io/instance: {{ .root.Release.Name }}
app.kubernetes.io/component: {{ .component }}
{{- end -}}

{{- define "cactus.labels" -}}
{{ include "cactus.selector" . }}
app.kubernetes.io/managed-by: {{ .root.Release.Service }}
helm.sh/chart: {{ printf "%s-%s" .root.Chart.Name .root.Chart.Version | replace "+" "_" }}
{{- end -}}

{{/* the value kept from the existing Secret, or a new random one: dict "root" . "name" secret "key" k "len" n */}}
{{- define "cactus.secretValue" -}}
{{- $existing := (lookup "v1" "Secret" .root.Release.Namespace .name) | default dict -}}
{{- $data := get $existing "data" | default dict -}}
{{- get $data .key | default (randAlphaNum (int .len) | b64enc) -}}
{{- end -}}

{{/* Secret holding admin-token, postgres-password, store-password, s3-access-key and s3-secret-key */}}
{{- define "cactus.credentials" -}}
{{- default (printf "%s-credentials" (include "cactus.fullname" .)) .Values.credentials.existingSecret -}}
{{- end -}}

{{/* ---- connection details: the bundled service, or the external one ---- */}}

{{- define "cactus.sql.host" -}}
{{- if .Values.postgres.enabled -}}{{ include "cactus.fullname" . }}-postgres
{{- else -}}{{ required "postgres.external.host is required when postgres.enabled=false" .Values.postgres.external.host }}{{- end -}}
{{- end -}}

{{- define "cactus.sql.port" -}}
{{- if .Values.postgres.enabled -}}5432{{- else -}}{{ .Values.postgres.external.port }}{{- end -}}
{{- end -}}

{{- define "cactus.keyval.endpoint" -}}
{{- if .Values.redis.enabled -}}{{ include "cactus.fullname" . }}-redis:6379
{{- else -}}{{ required "redis.external.endpoint is required when redis.enabled=false" .Values.redis.external.endpoint }}{{- end -}}
{{- end -}}

{{- define "cactus.store.endpoint" -}}
{{- if .Values.store.enabled -}}{{ include "cactus.fullname" . }}-store:6379
{{- else -}}{{ required "store.external.endpoint is required when store.enabled=false" .Values.store.external.endpoint }}{{- end -}}
{{- end -}}

{{/* empty when no history is kept */}}
{{- define "cactus.clickhouse.url" -}}
{{- if .Values.clickhouse.enabled -}}http://{{ include "cactus.fullname" . }}-clickhouse:8123
{{- else -}}{{ .Values.clickhouse.external.url }}{{- end -}}
{{- end -}}

{{- define "cactus.s3.endpoint" -}}
{{- if .Values.seaweedfs.enabled -}}http://{{ include "cactus.fullname" . }}-seaweedfs-s3:8333
{{- else -}}{{ required "seaweedfs.external.endpoint is required when seaweedfs.enabled=false" .Values.seaweedfs.external.endpoint }}{{- end -}}
{{- end -}}

{{- define "cactus.s3.secret" -}}
{{- if .Values.seaweedfs.enabled -}}{{ include "cactus.credentials" . }}
{{- else -}}{{ required "seaweedfs.external.existingSecret is required when seaweedfs.enabled=false" .Values.seaweedfs.external.existingSecret }}{{- end -}}
{{- end -}}

{{- define "cactus.s3.accessKey" -}}
{{- if .Values.seaweedfs.enabled -}}s3-access-key{{- else -}}{{ .Values.seaweedfs.external.accessKeyKey }}{{- end -}}
{{- end -}}

{{- define "cactus.s3.secretKey" -}}
{{- if .Values.seaweedfs.enabled -}}s3-secret-key{{- else -}}{{ .Values.seaweedfs.external.secretKeyKey }}{{- end -}}
{{- end -}}

{{- define "cactus.registry.endpoint" -}}
{{- if .Values.registry.enabled -}}localhost:{{ .Values.registry.nodePort }}
{{- else -}}{{ required "registry.external.endpoint is required when registry.enabled=false" .Values.registry.external.endpoint }}{{- end -}}
{{- end -}}

{{- define "cactus.docker.host" -}}
{{- if .Values.builder.enabled -}}tcp://{{ include "cactus.fullname" . }}-builder.{{ .Values.builder.namespace }}.svc:2375
{{- else -}}{{ .Values.builder.external.dockerHost }}{{- end -}}
{{- end -}}

{{- define "cactus.openbao.apiSecret" -}}
{{- if .Values.openbao.enabled -}}{{ include "cactus.fullname" . }}-openbao-api
{{- else -}}{{ .Values.openbao.external.existingSecret }}{{- end -}}
{{- end -}}

{{- define "cactus.publicUrl" -}}
{{- if .Values.publicUrl -}}{{ .Values.publicUrl }}
{{- else if and .Values.ingress.enabled .Values.ingress.host -}}{{ ternary "https" "http" .Values.ingress.tls.enabled }}://{{ .Values.ingress.host }}
{{- end -}}
{{- end -}}

{{- define "cactus.storageClass" -}}
{{- with .Values.persistence.storageClass }}
storageClassName: {{ . | quote }}
{{- end }}
{{- end -}}
