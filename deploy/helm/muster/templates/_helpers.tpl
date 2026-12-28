{{- define "muster.name" -}}{{- if contains "muster" .Release.Name -}}{{ .Release.Name | trunc 53 | trimSuffix "-" }}{{- else -}}{{ printf "%s-muster" .Release.Name | trunc 53 | trimSuffix "-" }}{{- end -}}{{- end -}}
{{- define "muster.selector" -}}
app.kubernetes.io/name: muster
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}
{{- define "muster.labels" -}}
{{ include "muster.selector" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ .Chart.Name }}-{{ .Chart.Version }}
{{- end -}}
{{- define "muster.image" -}}{{ .Values.image.repository }}{{ if .Values.image.digest }}@{{ .Values.image.digest }}{{ else }}:{{ .Values.image.tag | default .Chart.AppVersion }}{{ end }}{{- end -}}
{{- define "muster.host" -}}{{ (urlParse (required "publicUrl is required, e.g. https://chat.example.mil" .Values.publicUrl)).host }}{{- end -}}
{{- define "muster.sa" -}}{{ .Values.serviceAccount.name | default (ternary (include "muster.name" .) "default" .Values.serviceAccount.create) }}{{- end -}}
{{- define "muster.dbSecret" -}}{{- if .Values.cnpg.enabled -}}{{ include "muster.name" . }}-db-app{{- else -}}{{ required "set database.existingSecret, or cnpg.enabled=true" .Values.database.existingSecret }}{{- end -}}{{- end -}}
{{- define "muster.pvc" -}}{{ .Values.storage.disk.existingClaim | default (printf "%s-files" (include "muster.name" .)) }}{{- end -}}
{{- define "muster.mounts" -}}
- {name: database, mountPath: /etc/muster/database, readOnly: true}
- {name: tmp, mountPath: /tmp}
{{- if eq .Values.storage.driver "disk" }}
- {name: files, mountPath: /data}
{{- end }}
{{- if .Values.caBundle.configMap }}
- {name: ca, mountPath: /etc/muster/ca, readOnly: true}
{{- end }}
{{- end -}}
{{- define "muster.env" -}}
- {name: POD_NAME, valueFrom: {fieldRef: {fieldPath: metadata.name}}}
- {name: GOMEMLIMIT, value: {{ .Values.goMemLimit | quote }}}
- {name: MUSTER_DATABASE_URL_FILE, value: /etc/muster/database/{{ if .migrating }}{{ .Values.database.migrationUriKey | default .Values.database.uriKey }}{{ else }}{{ .Values.database.uriKey }}{{ end }}}
{{- with .Values.database.listenUriKey }}
- {name: MUSTER_DATABASE_LISTEN_URL_FILE, value: /etc/muster/database/{{ . }}}
{{- end }}
{{- if .Values.caBundle.configMap }}
- {name: SSL_CERT_DIR, value: "/etc/ssl/certs:/etc/pki/tls/certs:/etc/muster/ca"}
{{- end }}
{{- with .Values.extraEnv }}
{{ toYaml . }}
{{- end }}
{{- end -}}
