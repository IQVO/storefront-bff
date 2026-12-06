{{/*
Expand the name of the chart.
*/}}
{{- define "storefront-bff.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Create a default fully qualified app name.
*/}}
{{- define "storefront-bff.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{/*
Chart name and version as used by the chart label.
*/}}
{{- define "storefront-bff.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Common labels
*/}}
{{- define "storefront-bff.labels" -}}
helm.sh/chart: {{ include "storefront-bff.chart" . }}
{{ include "storefront-bff.selectorLabels" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{/*
Selector labels. The Deployment and the Service also pin
app.kubernetes.io/component (api): a Service selecting on these two alone would
select every component a future change adds.
*/}}
{{- define "storefront-bff.selectorLabels" -}}
app.kubernetes.io/name: {{ include "storefront-bff.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{/*
Create the name of the service account to use
*/}}
{{- define "storefront-bff.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "storefront-bff.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{/*
Image reference. The release job publishes the image as v<version> (and packages
the chart with appVersion <version>), so an empty image.tag means "v" + appVersion.
*/}}
{{- define "storefront-bff.image" -}}
{{ .Values.image.repository }}:{{ .Values.image.tag | default (printf "v%s" .Chart.AppVersion) }}
{{- end }}

{{/*
MANDATORY: cmd/api exits at boot naming every missing upstream base URL
(internal/config/config.go: UpstreamEnv). The chart fails the render naming the
values instead of crash-looping. There is no default and no way to switch an
upstream off: composing all six is what this edge is for.
*/}}
{{- define "storefront-bff.requireUpstreams" -}}
{{- range $u := list
  (dict "key" "productDiscoveryUrl" "env" "PRODUCT_DISCOVERY_URL")
  (dict "key" "deliveryPromiseUrl" "env" "DELIVERY_PROMISE_URL")
  (dict "key" "shoppingCartUrl" "env" "SHOPPING_CART_URL")
  (dict "key" "checkoutUrl" "env" "CHECKOUT_URL")
  (dict "key" "customerOrderingUrl" "env" "CUSTOMER_ORDERING_URL")
  (dict "key" "pricingUrl" "env" "PRICING_URL") -}}
{{- if not (index $.Values.config $u.key) -}}
{{- fail (printf "storefront-bff requires config.%s to be set (%s): cmd/api exits at boot naming every missing upstream base URL." $u.key $u.env) -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
extraEnv may not bring back what the chart owns: no *_MODE variable (this
service has no modes at all: the six upstreams over REST are the only runtime)
and none of the variables the chart renders itself (the same variable is never
set twice).
*/}}
{{- define "storefront-bff.requireCleanExtraEnv" -}}
{{- $owned := list "PORT" "COOKIE_SECURE" "PRODUCT_DISCOVERY_URL" "DELIVERY_PROMISE_URL" "SHOPPING_CART_URL" "CHECKOUT_URL" "CUSTOMER_ORDERING_URL" "PRICING_URL" "BUDGET_QUERY_MS" "BUDGET_COMMAND_MS" "BUDGET_CONFIRM_MS" "OTEL_EXPORTER_OTLP_ENDPOINT" "OTEL_SERVICE_NAME" "SERVICE_VERSION" "ENVIRONMENT" "LOG_LEVEL" "BUDGET_ASSISTANT_TURN_MS" "ASSISTANT_REASONER" "ASSISTANT_MAX_TOOL_CALLS" "ASSISTANT_DAILY_TOKEN_BUDGET" "ASSISTANT_RATE_PER_MINUTE" "LLM_MODEL" "LLM_BASE_URL" "ANTHROPIC_API_KEY" -}}
{{- range .Values.extraEnv -}}
{{- $name := toString .name -}}
{{- if hasSuffix "_MODE" $name -}}
{{- fail (printf "extraEnv sets %s: *_MODE variables do not exist here - storefront-bff composes the six upstreams over REST only, with no permissive, off or in-memory mode." $name) -}}
{{- end -}}
{{- if has $name $owned -}}
{{- fail (printf "extraEnv sets %s, which the chart renders from its own values: use that value instead." $name) -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
config.shutdownDrainDelay in whole seconds. NOT an env var: the binary reads no
SHUTDOWN_DRAIN_DELAY; this value only sizes the grace period below (endpoint
removal headroom before the listener closes). The chart accepts "Ns", "Nm" and
"0" because it needs the number; unset means 0 (no headroom).
*/}}
{{- define "storefront-bff.drainSeconds" -}}
{{- $raw := toString .Values.config.shutdownDrainDelay -}}
{{- if eq $raw "" -}}0
{{- else if eq $raw "0" -}}0
{{- else if regexMatch "^[0-9]+s$" $raw -}}{{ trimSuffix "s" $raw }}
{{- else if regexMatch "^[0-9]+m$" $raw -}}{{ mul 60 (int (trimSuffix "m" $raw)) }}
{{- else -}}
{{- fail (printf "config.shutdownDrainDelay is %q - want whole seconds (\"5s\"), minutes (\"1m\") or \"0\"." $raw) -}}
{{- end -}}
{{- end -}}

{{/*
The graceful shutdown is one step (cmd/api/main.go): on SIGTERM the listener
closes and srv.Shutdown gives in-flight requests up to 20s. Add
config.shutdownDrainDelay of endpoint-removal headroom before that. A grace
period that does not exceed drain + 20s SIGKILLs a request mid-flight, and the
shopper's action is lost.
*/}}
{{- define "storefront-bff.requireGracePeriod" -}}
{{- $need := add (int (include "storefront-bff.drainSeconds" .)) 20 -}}
{{- if le (int .Values.terminationGracePeriodSeconds) $need -}}
{{- fail (printf "terminationGracePeriodSeconds is %v - it must exceed %v (config.shutdownDrainDelay %vs + srv.Shutdown 20s): a shorter period SIGKILLs a request mid-flight." .Values.terminationGracePeriodSeconds $need (include "storefront-bff.drainSeconds" .)) -}}
{{- end -}}
{{- end -}}

{{/*
PORT is the container port the probes and the Service target.
*/}}
{{- define "storefront-bff.requireHttpPort" -}}
{{- if ne (toString .Values.config.port) (toString .Values.service.targetPort) -}}
{{- fail (printf "config.port is %q but service.targetPort is %v: the container port, the probes and the Service must agree." .Values.config.port .Values.service.targetPort) -}}
{{- end -}}
{{- end -}}

{{/*
The upstream call budgets are whole milliseconds; the binary rejects a
non-positive or non-numeric one at boot, so the chart rejects it at render.
*/}}
{{- define "storefront-bff.requireBudgets" -}}
{{- range $b := list "budgetQueryMs" "budgetCommandMs" "budgetConfirmMs" "budgetAssistantTurnMs" -}}
{{- $raw := toString (index $.Values.config $b) -}}
{{- if ne $raw "" -}}
{{- if not (regexMatch "^[0-9]+$" $raw) -}}
{{- fail (printf "config.%s is %q - want a positive whole number of milliseconds." $b $raw) -}}
{{- end -}}
{{- if le (int $raw) 0 -}}
{{- fail (printf "config.%s is %q - want a positive whole number of milliseconds." $b $raw) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
Every render-time requirement of the real runtime, in one include. The api
Deployment (always rendered) includes it, so a mis-set release fails
`helm template` / `helm install`.
*/}}
{{- define "storefront-bff.requireRealRuntime" -}}
{{- include "storefront-bff.requireUpstreams" . -}}
{{- include "storefront-bff.requireCleanExtraEnv" . -}}
{{- include "storefront-bff.requireBudgets" . -}}
{{- include "storefront-bff.requireGracePeriod" . -}}
{{- include "storefront-bff.requireHttpPort" . -}}
{{- include "storefront-bff.requireMcp" . -}}
{{- include "storefront-bff.requireA2a" . -}}
{{- include "storefront-bff.requireAssistant" . -}}
{{- end -}}

{{/*
The shopping assistant (docs/adr/0010). assistant.mode is deterministic or llm
(ASSISTANT_REASONER); cmd/api refuses to boot in llm without ANTHROPIC_API_KEY
or LLM_BASE_URL, so the chart refuses llm without assistant.llm.existingSecret or
with a base URL that is not absolute (it never renders
a Secret of its own). assistant.maxToolCalls is a whole number from 1 to 32;
assistant.dailyTokenBudget (ASSISTANT_DAILY_TOKEN_BUDGET) a whole number >= 1;
assistant.ratePerMinute (ASSISTANT_RATE_PER_MINUTE, docs/adr/0011) a whole number >= 1.
*/}}
{{- define "storefront-bff.requireAssistant" -}}
{{- $mode := toString .Values.assistant.mode -}}
{{- if not (has $mode (list "" "deterministic" "llm")) -}}
{{- fail (printf "assistant.mode is %q - want deterministic or llm." $mode) -}}
{{- end -}}
{{- if and (eq $mode "llm") (not .Values.assistant.llm.existingSecret) -}}
{{- fail "assistant.mode is llm but assistant.llm.existingSecret is not set: cmd/api needs ANTHROPIC_API_KEY from an existing Secret and refuses to boot without it." -}}
{{- end -}}
{{- if and (eq $mode "llm") (not (regexMatch "^https?://[^/@]+" (toString .Values.assistant.llm.baseUrl))) -}}
{{- fail "assistant.mode is llm but assistant.llm.baseUrl is not an absolute http(s) URL: cmd/api requires LLM_BASE_URL then." -}}
{{- end -}}
{{- $calls := toString .Values.assistant.maxToolCalls -}}
{{- if ne $calls "" -}}
{{- if or (not (regexMatch "^[0-9]+$" $calls)) (lt (int $calls) 1) (gt (int $calls) 32) -}}
{{- fail (printf "assistant.maxToolCalls is %q - want a whole number from 1 to 32." $calls) -}}
{{- end -}}
{{- end -}}
{{- $budget := .Values.assistant.dailyTokenBudget -}}
{{- if and (kindIs "float64" $budget) (ne $budget (float64 (int64 $budget))) -}}
{{- fail (printf "assistant.dailyTokenBudget is %v - want a whole number of tokens, at least 1." $budget) -}}
{{- end -}}
{{- $tokens := include "storefront-bff.dailyTokenBudget" . -}}
{{- if ne $tokens "" -}}
{{- if or (not (regexMatch "^[0-9]+$" $tokens)) (lt (int64 $tokens) 1) -}}
{{- fail (printf "assistant.dailyTokenBudget is %q - want a whole number of tokens, at least 1." $tokens) -}}
{{- end -}}
{{- end -}}
{{- $rate := toString .Values.assistant.ratePerMinute -}}
{{- if ne $rate "" -}}
{{- if or (not (regexMatch "^[0-9]+$" $rate)) (lt (int $rate) 1) -}}
{{- fail (printf "assistant.ratePerMinute is %q - want a whole number of requests per minute, at least 1 (ASSISTANT_RATE_PER_MINUTE)." $rate) -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
assistant.dailyTokenBudget as the binary reads it: a values-file number is a
float64 in helm (2000000 would print as 2e+06), so numbers render as whole
numbers; anything else renders as given (and requireAssistant refuses it).
*/}}
{{- define "storefront-bff.dailyTokenBudget" -}}
{{- $v := .Values.assistant.dailyTokenBudget -}}
{{- if or (kindIs "float64" $v) (kindIs "int64" $v) (kindIs "int" $v) -}}
{{- int64 $v -}}
{{- else -}}
{{- toString $v -}}
{{- end -}}
{{- end -}}

{{/*
Name of the MCP component's Deployment, Service and route.
*/}}
{{- define "storefront-bff.mcpFullname" -}}
{{- printf "%s-mcp" (include "storefront-bff.fullname" .) | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
The MCP server (cmd/mcp, docs/adr/0008-mcp-surface.md) is OFF by default. When
on, the chart refuses to render without what the binary refuses to boot
without: STOREFRONT_WEB_URL, an absolute http(s) URL (the base of the
continue_url prepare_checkout returns). The listen address must match the
container and Service ports, the route needs the Agent Router parentRef the
platform supplies (never a fallback to the Kong gatewayApi.parentRefs), and
mcp.extraEnv may not set what the chart renders or a *_MODE variable.
*/}}
{{- define "storefront-bff.requireMcp" -}}
{{- if .Values.mcp.enabled -}}
{{- if not (regexMatch "^https?://[^/?#@ ]+(/[^?# ]*)?$" (toString .Values.mcp.storefrontWebUrl)) -}}
{{- fail "storefront-bff requires mcp.storefrontWebUrl (STOREFRONT_WEB_URL) when mcp.enabled: an absolute http(s) URL of the web storefront, without user info, query or fragment; cmd/mcp refuses to boot without it." -}}
{{- end -}}
{{- if not (hasSuffix (printf ":%v" .Values.mcp.service.targetPort) (toString .Values.mcp.httpAddr)) -}}
{{- fail (printf "mcp.httpAddr is %q but mcp.service.targetPort is %v: the container port, the probes and the Service must agree." .Values.mcp.httpAddr .Values.mcp.service.targetPort) -}}
{{- end -}}
{{- $owned := list "MCP_ADDR" "STOREFRONT_WEB_URL" "PRODUCT_DISCOVERY_URL" "DELIVERY_PROMISE_URL" "SHOPPING_CART_URL" "CHECKOUT_URL" "CUSTOMER_ORDERING_URL" "PRICING_URL" "BUDGET_QUERY_MS" "BUDGET_COMMAND_MS" "BUDGET_CONFIRM_MS" "OTEL_EXPORTER_OTLP_ENDPOINT" "OTEL_SERVICE_NAME" "SERVICE_VERSION" "ENVIRONMENT" "LOG_LEVEL" -}}
{{- range .Values.mcp.extraEnv -}}
{{- $name := toString .name -}}
{{- if hasSuffix "_MODE" $name -}}
{{- fail (printf "mcp.extraEnv sets %s: *_MODE variables do not exist here." $name) -}}
{{- end -}}
{{- if has $name $owned -}}
{{- fail (printf "mcp.extraEnv sets %s, which the chart renders from its own values: use that value instead." $name) -}}
{{- end -}}
{{- end -}}
{{- if .Values.mcp.route.enabled -}}
{{- range .Values.mcp.route.parentRefs -}}
{{- if not .name -}}
{{- fail "mcp.route.enabled needs mcp.route.parentRefs naming the Agent Router Gateway (agent-router in envoy-gateway-system, supplied by warehouse-infra helm-values/_platform.yaml): MCP routes never attach to the Kong Gateway and never fall back to gatewayApi.parentRefs." -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
Name of the A2A component's Deployment, Service and route.
*/}}
{{- define "storefront-bff.a2aFullname" -}}
{{- printf "%s-a2a" (include "storefront-bff.fullname" .) | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
The A2A agent (cmd/a2a, docs/adr/0009-a2a-agent.md) is OFF by default. When on, the
chart refuses to render without what the binary refuses to boot without:
STOREFRONT_WEB_URL (a2a.storefrontWebUrl), an absolute http(s) URL (the base of the
continue_url prepare_checkout returns). A2A_AGENT_URL is mandatory in the binary too,
but the chart defaults it to this release's in-cluster Service DNS; an override must be
absolute. The listen address must match the container and Service ports, the route needs
the Agent Router parentRef the platform supplies (a2a.route.parentRefs; never a fallback
to the Kong gatewayApi.parentRefs), and a2a.extraEnv may not set what the chart renders
or a *_MODE variable. The agent has no database and no broker: neither is rendered.
*/}}
{{- define "storefront-bff.requireA2a" -}}
{{- if .Values.a2a.enabled -}}
{{- if not (regexMatch "^https?://[^/?#@ ]+(/[^?# ]*)?$" (toString .Values.a2a.storefrontWebUrl)) -}}
{{- fail "storefront-bff requires a2a.storefrontWebUrl (STOREFRONT_WEB_URL) when a2a.enabled: an absolute http(s) URL of the web storefront, without user info, query or fragment; cmd/a2a refuses to boot without it." -}}
{{- end -}}
{{- if and .Values.a2a.agentUrl (not (regexMatch "^https?://[^/?#@ ]+(/[^?# ]*)?$" (toString .Values.a2a.agentUrl))) -}}
{{- fail "a2a.agentUrl (A2A_AGENT_URL) must be an absolute http(s) URL without user info, query or fragment; leave it empty for this release's in-cluster Service DNS." -}}
{{- end -}}
{{- if not (hasSuffix (printf ":%v" .Values.a2a.service.targetPort) (toString .Values.a2a.httpAddr)) -}}
{{- fail (printf "a2a.httpAddr is %q but a2a.service.targetPort is %v: the container port, the probes and the Service must agree." .Values.a2a.httpAddr .Values.a2a.service.targetPort) -}}
{{- end -}}
{{- $owned := list "A2A_ADDR" "A2A_AGENT_URL" "STOREFRONT_WEB_URL" "PRODUCT_DISCOVERY_URL" "DELIVERY_PROMISE_URL" "SHOPPING_CART_URL" "CHECKOUT_URL" "CUSTOMER_ORDERING_URL" "PRICING_URL" "BUDGET_QUERY_MS" "BUDGET_COMMAND_MS" "BUDGET_CONFIRM_MS" "OTEL_EXPORTER_OTLP_ENDPOINT" "OTEL_SERVICE_NAME" "SERVICE_VERSION" "ENVIRONMENT" "LOG_LEVEL" -}}
{{- range .Values.a2a.extraEnv -}}
{{- $name := toString .name -}}
{{- if hasSuffix "_MODE" $name -}}
{{- fail (printf "a2a.extraEnv sets %s: *_MODE variables do not exist here." $name) -}}
{{- end -}}
{{- if has $name $owned -}}
{{- fail (printf "a2a.extraEnv sets %s, which the chart renders from its own values: use that value instead." $name) -}}
{{- end -}}
{{- end -}}
{{- if .Values.a2a.route.enabled -}}
{{- range .Values.a2a.route.parentRefs -}}
{{- if not .name -}}
{{- fail "a2a.route.enabled needs a2a.route.parentRefs naming the Agent Router Gateway (agent-router in envoy-gateway-system, supplied by the platform anchor a2a.route.parentRefs of warehouse-infra helm-values/_platform.yaml): A2A routes never attach to the Kong Gateway and never fall back to gatewayApi.parentRefs." -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
Comma-joined names of this chart's enabled SHARED KongPlugins (cors,
opentelemetry, prometheus), for the konghq.com/plugins annotation on every
HTTPRoute this chart renders. Empty string (annotation omitted) when none are
enabled. The assistant rate limit is not shared: only the assistant route
carries it (storefront-bff.assistantRoutePlugins).
*/}}
{{- define "storefront-bff.kongPluginNames" -}}
{{- $names := list -}}
{{- range $name, $cfg := .Values.kongPlugins -}}
{{- if and $cfg.enabled (ne $name "assistantRateLimit") -}}
{{- $names = append $names (printf "%s-%s" (include "storefront-bff.fullname" $) $name) -}}
{{- end -}}
{{- end -}}
{{- join "," $names -}}
{{- end -}}

{{/*
The assistant rate limit's KongPlugin (docs/adr/0011) and the plugins of the
assistant route: the shared ones plus the rate limit.
*/}}
{{- define "storefront-bff.assistantRateLimitName" -}}
{{- printf "%s-assistant-rate-limit" (include "storefront-bff.fullname" .) -}}
{{- end -}}

{{- define "storefront-bff.assistantRoutePlugins" -}}
{{- $shared := include "storefront-bff.kongPluginNames" . -}}
{{- if $shared -}}
{{- printf "%s,%s" $shared (include "storefront-bff.assistantRateLimitName" .) -}}
{{- else -}}
{{- include "storefront-bff.assistantRateLimitName" . -}}
{{- end -}}
{{- end -}}
