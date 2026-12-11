{{- define "zonetax.name" -}}
zonetax
{{- end -}}

{{- define "zonetax.fullname" -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "zonetax.labels" -}}
app.kubernetes.io/name: {{ include "zonetax.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{- define "zonetax.selectorLabels" -}}
app.kubernetes.io/name: {{ include "zonetax.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "zonetax.serviceAccountName" -}}
{{- if .Values.serviceAccount.create -}}
{{ default (include "zonetax.fullname" .) .Values.serviceAccount.name }}
{{- else -}}
{{ default "default" .Values.serviceAccount.name }}
{{- end -}}
{{- end -}}

{{/*
GOMEMLIMIT for the collector, as a byte count below its memory limit.

GOMEMLIMIT is a soft target the Go runtime may briefly exceed. Setting it equal to the
container's hard limit therefore converts normal GC overshoot into an OOMKill, which is
exactly what happened on a 7-node cluster (~188Mi against a 256Mi limit, killed every
~15 minutes). Targeting a fraction of the limit leaves the GC room to work.

collector.goMemLimitPercent is applied to collector.resources.limits.memory. If no limit is
set, GOMEMLIMIT is left empty so the runtime behaves as it would without this chart.
*/}}
{{- define "zonetax.collectorGoMemLimit" -}}
{{- $lim := "" -}}
{{- with .Values.collector.resources -}}
{{- with .limits -}}
{{- $lim = .memory | default "" -}}
{{- end -}}
{{- end -}}
{{- if $lim -}}
{{- $pct := .Values.collector.goMemLimitPercent | default 80 | int -}}
{{- $s := $lim | toString -}}
{{- $bytes := 0 -}}
{{- if hasSuffix "Gi" $s -}}
{{- $bytes = mulf (trimSuffix "Gi" $s | float64) 1073741824 | int64 -}}
{{- else if hasSuffix "Mi" $s -}}
{{- $bytes = mulf (trimSuffix "Mi" $s | float64) 1048576 | int64 -}}
{{- else if hasSuffix "Ki" $s -}}
{{- $bytes = mulf (trimSuffix "Ki" $s | float64) 1024 | int64 -}}
{{- else if hasSuffix "G" $s -}}
{{- $bytes = mulf (trimSuffix "G" $s | float64) 1000000000 | int64 -}}
{{- else if hasSuffix "M" $s -}}
{{- $bytes = mulf (trimSuffix "M" $s | float64) 1000000 | int64 -}}
{{- else -}}
{{- $bytes = $s | int64 -}}
{{- end -}}
{{- div (mul $bytes $pct) 100 -}}
{{- end -}}
{{- end -}}
