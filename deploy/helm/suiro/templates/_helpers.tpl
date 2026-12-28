{{/*
A whole number as quoted plain decimal text, whether the value is a number or a string.
Takes name (the value's path) and value; fails the render on anything else, which a cast would turn into 0.
*/}}
{{- define "suiro.int" -}}
{{- /* JSON keeps a large float such as an App ID out of exponent notation. */ -}}
{{- $s := ternary (toString .value) (toJson .value) (kindIs "string" .value) -}}
{{- if not (regexMatch "^[0-9]+$" $s) -}}
{{- fail (printf "%s must be a whole number, got %s" .name $s) -}}
{{- end -}}
{{- regexReplaceAll "^0+([0-9])" $s "${1}" | quote -}}
{{- end -}}

{{- define "suiro.fullname" -}}
{{- .Release.Name | trunc 40 | trimSuffix "-" -}}
{{- end -}}

{{/*
Size of the database volume already in the namespace, empty without one. A StatefulSet's claim template cannot change,
so it wins over the claim; an uninstall keeps the claim but not the StatefulSet.
*/}}
{{- define "suiro.installedVolumeSize" -}}
{{- $sts := printf "%s-postgresql" (include "suiro.fullname" .) -}}
{{- $installed := lookup "apps/v1" "StatefulSet" .Release.Namespace $sts -}}
{{- if $installed -}}
{{- (index $installed.spec.volumeClaimTemplates 0).spec.resources.requests.storage -}}
{{- else -}}
{{- $claim := lookup "v1" "PersistentVolumeClaim" .Release.Namespace (printf "data-%s-0" $sts) -}}
{{- if $claim }}{{ $claim.spec.resources.requests.storage }}{{ end -}}
{{- end -}}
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
  value: {{ include "suiro.int" (dict "name" "messageLimitMiB" "value" .root.Values.messageLimitMiB) }}
- name: SUIRO_SNAPSHOT_OBJECT_LIMIT
  value: {{ include "suiro.int" (dict "name" "snapshotObjectLimit" "value" .root.Values.snapshotObjectLimit) }}
{{- if .heartbeat }}
- name: SUIRO_COLLECTOR_HEARTBEAT
  value: {{ .root.Values.collectorHeartbeat | quote }}
{{- end }}
{{- end -}}

{{/* A value as quoted text; a whole number from a values file is a float, which quote alone can print as 6e+07. */}}
{{- define "suiro.envValue" -}}
{{- if and (kindIs "float64" .) (eq . (floor .)) -}}
{{- toJson . | quote -}}
{{- else -}}
{{- quote . -}}
{{- end -}}
{{- end -}}

{{/* Extra env from a values map, in key order. */}}
{{- define "suiro.extraEnv" -}}
{{- range $k, $v := . }}
- name: {{ $k }}
  value: {{ include "suiro.envValue" $v }}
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
