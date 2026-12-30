{{/*
Every template starts with this. A trial fills in what production has to state, then all problems are reported in one message.
Values that came with a later chart are read as (.Values.x).y, so that --reuse-values from an older release still renders.
*/}}
{{- define "idaten.prepare" -}}
{{- $v := .Values -}}
{{- $trial := ($v.trial).enabled -}}
{{- /* The chart used to be called muster and named its objects after itself. In place, this one would start with an empty database and no files. */ -}}
{{- $old := (contains "muster" .Release.Name | ternary .Release.Name (printf "%s-muster" .Release.Name)) | trunc 53 | trimSuffix "-" -}}
{{- if eq "muster" (dig "metadata" "labels" "app.kubernetes.io/name" "" (lookup "apps/v1" "Deployment" .Release.Namespace $old)) -}}
{{- fail (printf "\n\nThis release was installed under the chart's old name, muster. Upgrading it in place would start with an empty database and no files, so nothing was changed.\nThe way across is in docs/OPERATIONS.md, under \"Coming from the chart called muster\".\n") -}}
{{- end -}}
{{- $_ := set $v "publicUrl" ($v.publicUrl | trimSuffix "/") -}}
{{- if $trial -}}
{{- $name := include "idaten.name" . -}}
{{- $_ := set $v "publicUrl" ($v.publicUrl | default "http://localhost:8080") -}}
{{- $_ := set $v "replicas" 1 -}}
{{- $_ := set $v "localLogin" true -}}
{{- $_ := set $v.autoscaling "enabled" false -}}
{{- $_ := set $v.storage "driver" "disk" -}}
{{- $_ := set $v.storage.disk "size" $v.trial.filesSize -}}
{{- $_ := set $v.secret "existingSecret" (printf "%s-trial" $name) -}}
{{- $_ := set $v "database" (merge (dict "existingSecret" (printf "%s-trial" $name) "uriKey" "uri" "listenUriKey" "" "migrationUriKey" "") $v.database) -}}
{{- $_ := set $v.networkPolicy "databaseSelector" (include "idaten.trialDatabaseSelector" . | fromYaml) -}}
{{- end -}}
{{- $one := and (eq (int $v.replicas) 1) (not $v.autoscaling.enabled) -}}
{{- if not $v.storage.disk.accessModes -}}{{- $_ := set $v.storage.disk "accessModes" (list (ternary "ReadWriteOnce" "ReadWriteMany" $one)) -}}{{- end -}}
{{- $p := list -}}
{{- if not $v.publicUrl -}}{{- $p = append $p "publicUrl: the address people will open, such as https://chat.example.mil" -}}{{- end -}}
{{- if not $v.image.repository -}}{{- $p = append $p "image.repository: where you pushed the image, such as registry.example.mil/platform/idaten" -}}{{- end -}}
{{- if not (or $v.oidc.issuer $v.localLogin) -}}{{- $p = append $p "oidc.issuer: your Keycloak realm, such as https://keycloak.example.mil/realms/platform (or localLogin=true for accounts with passwords)" -}}{{- end -}}
{{- if not (or $v.database.existingSecret $v.cnpg.enabled) -}}{{- $p = append $p "database.existingSecret: a secret whose key \"uri\" holds a PostgreSQL address (or cnpg.enabled=true to create a cluster with CloudNativePG)" -}}{{- end -}}
{{- if and (eq $v.storage.driver "s3") (not (and $v.storage.s3.bucket $v.storage.s3.endpoint)) -}}{{- $p = append $p "storage.s3.endpoint and storage.s3.bucket: where files go (or storage.driver=disk for a volume)" -}}{{- end -}}
{{- if and (eq $v.storage.driver "disk") (not $one) (not $v.storage.disk.existingClaim) (not (has "ReadWriteMany" $v.storage.disk.accessModes)) -}}{{- $p = append $p "storage.disk.accessModes: several pods share the files, so this needs ReadWriteMany (or replicas=1, or S3)" -}}{{- end -}}
{{- if and $v.httpRoute.enabled (not $v.httpRoute.parentRefs) -}}{{- $p = append $p "httpRoute.parentRefs: the Gateway to attach to, such as [{name: shared, namespace: gateway-system}]" -}}{{- end -}}
{{- if and $trial $v.cnpg.enabled -}}{{- $p = append $p "trial.enabled and cnpg.enabled: choose one; a trial brings its own database" -}}{{- end -}}
{{- if and $trial $v.vault.enabled -}}{{- $p = append $p "trial.enabled and vault.enabled: choose one; a trial makes its own secrets" -}}{{- end -}}
{{- /* Only a real cluster lists kinds. "helm template" on its own does not, and then nothing can be said about it. */ -}}
{{- if .Capabilities.APIVersions.Has "v1/Pod" -}}
{{- range $use := list (list $v.cnpg.enabled "postgresql.cnpg.io/v1" "cnpg.enabled" "CloudNativePG") (list $v.vault.enabled "secrets.hashicorp.com/v1beta1" "vault.enabled" "the Vault Secrets Operator") (list $v.httpRoute.enabled "gateway.networking.k8s.io/v1" "httpRoute.enabled" "the Gateway API") (list (or $v.monitoring.serviceMonitor.enabled $v.monitoring.prometheusRule.enabled) "monitoring.coreos.com/v1" "monitoring" "the Prometheus Operator") (list (and $v.networkPolicy.enabled (eq $v.networkPolicy.flavor "cilium")) "cilium.io/v2" "networkPolicy.flavor=cilium" "Cilium") -}}
{{- if and (index $use 0) (not ($.Capabilities.APIVersions.Has (index $use 1))) -}}{{- $p = append $p (printf "%s: this cluster does not have %s (%s)" (index $use 2) (index $use 3) (index $use 1)) -}}{{- end -}}
{{- end -}}
{{- end -}}
{{- if $p -}}
{{- if and (not $trial) (gt (len $p) 2) -}}{{- $p = append $p "Only trying it out? Set trial.enabled=true and image.repository; nothing else is needed." -}}{{- end -}}
{{- fail (printf "\n\nIdaten needs a few settings before it can be installed:\n  - %s\n" (join "\n  - " $p)) -}}
{{- end -}}
{{- end -}}
{{- define "idaten.trialDatabaseSelector" -}}
app.kubernetes.io/name: idaten-postgres
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}
{{- define "idaten.name" -}}{{- if contains "idaten" .Release.Name -}}{{ .Release.Name | trunc 53 | trimSuffix "-" }}{{- else -}}{{ printf "%s-idaten" .Release.Name | trunc 53 | trimSuffix "-" }}{{- end -}}{{- end -}}
{{- define "idaten.selector" -}}
app.kubernetes.io/name: idaten
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}
{{- define "idaten.labels" -}}
{{ include "idaten.selector" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ .Chart.Name }}-{{ .Chart.Version }}
{{- end -}}
{{- define "idaten.image" -}}{{ .Values.image.repository }}{{ if .Values.image.digest }}@{{ .Values.image.digest }}{{ else }}:{{ .Values.image.tag | default .Chart.AppVersion }}{{ end }}{{- end -}}
{{- define "idaten.host" -}}{{ (urlParse .Values.publicUrl).host }}{{- end -}}
{{- define "idaten.sa" -}}{{ .Values.serviceAccount.name | default (ternary (include "idaten.name" .) "default" .Values.serviceAccount.create) }}{{- end -}}
{{- define "idaten.dbSecret" -}}{{- if .Values.cnpg.enabled -}}{{ include "idaten.name" . }}-db-app{{- else -}}{{ .Values.database.existingSecret }}{{- end -}}{{- end -}}
{{- define "idaten.pvc" -}}{{ .Values.storage.disk.existingClaim | default (printf "%s-files" (include "idaten.name" .)) }}{{- end -}}
{{- define "idaten.mounts" -}}
- {name: database, mountPath: /etc/idaten/database, readOnly: true}
- {name: tmp, mountPath: /tmp}
{{- if eq .Values.storage.driver "disk" }}
- {name: files, mountPath: /data}
{{- end }}
{{- if .Values.caBundle.configMap }}
- {name: ca, mountPath: /etc/idaten/ca, readOnly: true}
{{- end }}
{{- end -}}
{{- define "idaten.env" -}}
- {name: POD_NAME, valueFrom: {fieldRef: {fieldPath: metadata.name}}}
- {name: GOMEMLIMIT, value: {{ .Values.goMemLimit | quote }}}
- {name: IDATEN_DATABASE_URL_FILE, value: /etc/idaten/database/{{ if .migrating }}{{ .Values.database.migrationUriKey | default .Values.database.uriKey }}{{ else }}{{ .Values.database.uriKey }}{{ end }}}
{{- with .Values.database.listenUriKey }}
- {name: IDATEN_DATABASE_LISTEN_URL_FILE, value: /etc/idaten/database/{{ . }}}
{{- end }}
{{- if .Values.caBundle.configMap }}
- {name: SSL_CERT_DIR, value: "/etc/ssl/certs:/etc/pki/tls/certs:/etc/idaten/ca"}
{{- end }}
{{- with .Values.extraEnv }}
{{ toYaml . }}
{{- end }}
{{- end -}}
