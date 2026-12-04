{{- define "shop.name" -}}
{{ .Release.Name }}-{{ .Values.component }}
{{- end -}}
{{- define "shop.labels" -}}
app: {{ include "shop.name" . }}
tier: web
{{- end -}}
