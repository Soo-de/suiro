{{/* A whole number as plain decimal text, whether the value is a float or a string. */}}
{{- define "suiro.int" -}}
{{- int64 . | toString | quote -}}
{{- end -}}

{{- define "suiro.fullname" -}}
{{- .Release.Name | trunc 40 | trimSuffix "-" -}}
{{- end -}}

{{- define "suiro.selectorLabels" -}}
app.kubernetes.io/name: suiro
app.kubernetes.io/instance: {{ .root.Release.Name }}
app.kubernetes.io/component: {{ .component }}
{{- end -}}

{{- define "suiro.labels" -}}
{{ include "suiro.selectorLabels" . }}
app.kubernetes.io/version: {{ .root.Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .root.Release.Service }}
helm.sh/chart: {{ printf "%s-%s" .root.Chart.Name .root.Chart.Version }}
{{- end -}}

{{- define "suiro.image" -}}
{{- if .Values.image.digest -}}
{{ .Values.image.repository }}@{{ .Values.image.digest }}
{{- else -}}
{{ .Values.image.repository }}:{{ .Values.image.tag | default (printf "v%s" .Chart.AppVersion) }}
{{- end -}}
{{- end -}}

{{/* Env shared by every program; pass heartbeat=true for the collector pair. */}}
{{- define "suiro.sharedEnv" -}}
- name: SUIRO_LOG_LEVEL
  value: {{ .root.Values.logLevel | quote }}
- name: SUIRO_MESSAGE_LIMIT_MIB
  value: {{ include "suiro.int" .root.Values.messageLimitMiB }}
- name: SUIRO_SNAPSHOT_OBJECT_LIMIT
  value: {{ include "suiro.int" .root.Values.snapshotObjectLimit }}
{{- if .heartbeat }}
- name: SUIRO_COLLECTOR_HEARTBEAT
  value: {{ .root.Values.collectorHeartbeat | quote }}
{{- end }}
{{- end -}}

{{/* Extra env from a values map, in key order. */}}
{{- define "suiro.extraEnv" -}}
{{- range $k, $v := . }}
- name: {{ $k }}
  value: {{ $v | quote }}
{{- end }}
{{- end -}}

{{- define "suiro.podSecurityContext" -}}
runAsNonRoot: true
runAsUser: 65532
runAsGroup: 65532
fsGroup: 65532
seccompProfile:
  type: RuntimeDefault
{{- end -}}

{{- define "suiro.containerSecurityContext" -}}
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
capabilities:
  drop: [ALL]
{{- end -}}

{{- define "suiro.serviceAccount" -}}
apiVersion: v1
kind: ServiceAccount
metadata:
  name: {{ include "suiro.fullname" .root }}-{{ .component }}
  namespace: {{ .root.Release.Namespace }}
  labels:
    {{- include "suiro.labels" . | nindent 4 }}
automountServiceAccountToken: false
{{- end -}}

{{- define "suiro.nodeSelector" -}}
{{- with .Values.nodeSelector }}
nodeSelector:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- end -}}
