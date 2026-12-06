#!/usr/bin/env python3
"""Assert this chart's Kong configuration contract (fleet decision 2026-10-13).

ALL Kong configuration -- routes AND plugins -- belongs to the application's Helm chart, not warehouse-infra
Terraform. Chart-rendered objects are Helm/ArgoCD reconciled forever; the old Terraform-side objects vanished on a
cluster rebuild. This test is the sensor for that decision. It fails if:
  * the default values (ci/default-values.yaml) render any Kong object or HTTPRoute (standalone installs must be unaffected),
  * any enabled HTTPRoute renders WITHOUT the konghq.com/plugins annotation,
  * the annotation names KongPlugins the chart does not render,
  * any auth/authorization plugin is configured (forbidden fleet-wide),
  * the MCP route does not rewrite its prefix to /mcp or the reports route to /reports,
  * the MCP route carries ANY konghq.com/* annotation or attaches to the Kong Gateway: MCP is served by the Agent
    Router (Envoy Gateway, warehouse-infra ADR 0015), the Kong plugins do not apply to it,
  * the A2A route (ADR 0009) does not rewrite its prefix to /, carries ANY konghq.com/* annotation or attaches to
    the Kong Gateway: A2A is served by the Agent Router too (warehouse-infra ADR 0014),
  * the CORS plugin does not allow Idempotency-Key and If-Match, does not expose ETag, Idempotency-Replayed,
    Retry-After and Mcp-Session-Id, or allows origin "*",
  * the assistant rate limit (ADR 0011) renders while off, or, when on, is not a rate-limiting plugin
    (minute/hour from values, limit_by ip, policy local) attached ONLY to a second HTTPRoute <release>-assistant
    with Exact matches for the two assistant paths (same rewrite, Gateway and backend as the main route).

The enabled render uses ci/all-components-values.yaml (every route on) with the three plugins switched on.
Run: python3 charts/storefront-bff/tests/test_kong_config.py   (needs helm and PyYAML)
"""

from __future__ import annotations

import subprocess
import sys
from pathlib import Path

CHART = Path(__file__).resolve().parents[1]
FORBIDDEN_PLUGINS = {
    "basic-auth", "key-auth", "jwt", "oauth2", "oidc", "acl",
    "hmac-auth", "ldap-auth", "mtls", "session", "request-termination",
}
PLUGINS_ON = [
    "--set", "kongPlugins.cors.enabled=true",
    "--set", "kongPlugins.prometheus.enabled=true",
    "--set", "kongPlugins.opentelemetry.enabled=true",
]


def render(values_file: str, extra: list[str]) -> list[dict]:
    out = subprocess.run(
        ["helm", "template", "storefront-bff", str(CHART), "-f", str(CHART / "ci" / values_file), *extra],
        capture_output=True, text=True, check=True,
    ).stdout
    try:
        import yaml  # type: ignore
    except ModuleNotFoundError:  # pragma: no cover - environment guard
        print("FAIL: PyYAML not available; a Kong contract test must not pass vacuously", file=sys.stderr)
        raise SystemExit(1)
    return [d for d in yaml.safe_load_all(out) if d]


ASSISTANT_PATHS = ["/api/storefront/assistant/turns", "/api/storefront/assistant/feedback"]


def check_assistant_rate_limit(failures: list[str]) -> None:
    """ADR 0011, the Kong half of the assistant rate limit (default off).

    Off (the three plugins on, assistantRateLimit not): no rate-limiting plugin and no assistant route.
    On: a KongPlugin <release>-assistant-rate-limit (rate-limiting, minute/hour from values, limit_by ip,
    policy local) and an HTTPRoute <release>-assistant with an Exact match per assistant path, rewritten to the
    path without /api/storefront, on the main route's parentRefs and backend, annotated with the three shared
    plugins plus the rate limit; the main route never carries the rate limit.
    """
    off = render("all-components-values.yaml", PLUGINS_ON)
    if any(d.get("kind") == "KongPlugin" and d.get("plugin") == "rate-limiting" for d in off):
        failures.append("a rate-limiting KongPlugin renders while kongPlugins.assistantRateLimit is off")
    if any(d.get("kind") == "HTTPRoute" and d["metadata"]["name"].endswith("-assistant") for d in off):
        failures.append("the assistant HTTPRoute renders while kongPlugins.assistantRateLimit is off")

    on = render("all-components-values.yaml", PLUGINS_ON + ["--set", "kongPlugins.assistantRateLimit.enabled=true"])
    plugins = {d["metadata"]["name"]: d for d in on if d.get("kind") == "KongPlugin"}
    routes = {d["metadata"]["name"]: d for d in on if d.get("kind") == "HTTPRoute"}
    limit = plugins.get("storefront-bff-assistant-rate-limit")
    if not limit:
        failures.append(f"no KongPlugin storefront-bff-assistant-rate-limit when enabled (got {sorted(plugins)})")
    else:
        want = {"minute": 20, "hour": 300, "limit_by": "ip", "policy": "local"}
        got = {k: limit.get("config", {}).get(k) for k in want}
        if limit.get("plugin") != "rate-limiting" or got != want:
            failures.append(f"assistant rate limit plugin is {limit.get('plugin')} {got}, want rate-limiting {want}")
    route = routes.get("storefront-bff-assistant")
    main = routes.get("storefront-bff")
    if not route or not main:
        failures.append(f"want the main and the assistant HTTPRoutes when enabled, got {sorted(routes)}")
        return
    shared = {"storefront-bff-cors", "storefront-bff-prometheus", "storefront-bff-opentelemetry"}
    ann = set((route["metadata"].get("annotations") or {}).get("konghq.com/plugins", "").split(","))
    if ann != shared | {"storefront-bff-assistant-rate-limit"}:
        failures.append(f"assistant route plugins are {sorted(ann)}, want the shared three plus the rate limit")
    # Kong's traditional router breaks a tie between regex paths by age, so the
    # newer assistant route must outrank the main route explicitly (ADR 0011).
    prio = route["metadata"].get("annotations", {}).get("konghq.com/regex-priority")
    if prio != "100":
        failures.append(f"assistant route konghq.com/regex-priority is {prio!r}, want '100'")
    main_ann = set((main["metadata"].get("annotations") or {}).get("konghq.com/plugins", "").split(","))
    if main_ann != shared:
        failures.append(f"main route plugins are {sorted(main_ann)}, want only the shared three (never the rate limit)")
    paths = []
    for rule in route["spec"].get("rules", []):
        for m in rule.get("matches", []):
            if m.get("path", {}).get("type") != "Exact":
                failures.append(f"assistant route match {m} is not Exact: it must win over the main PathPrefix route")
            paths.append(m.get("path", {}).get("value"))
        rewrites = [f["urlRewrite"]["path"] for f in rule.get("filters", []) if f.get("type") == "URLRewrite"]
        target = rule["matches"][0]["path"]["value"].removeprefix("/api/storefront")
        if rewrites != [{"type": "ReplaceFullPath", "replaceFullPath": target}]:
            failures.append(f"assistant route rewrite {rewrites}, want ReplaceFullPath {target} (strip /api/storefront)")
        if rule.get("backendRefs") != main["spec"]["rules"][0].get("backendRefs"):
            failures.append("assistant route does not send to the main route's backend")
    if paths != ASSISTANT_PATHS:
        failures.append(f"assistant route paths {paths}, want {ASSISTANT_PATHS}")
    if route["spec"].get("parentRefs") != main["spec"].get("parentRefs"):
        failures.append("assistant route is not on the main route's Gateway")

    tuned = render("all-components-values.yaml", PLUGINS_ON + ["--set", "kongPlugins.assistantRateLimit.enabled=true",
                                                               "--set", "kongPlugins.assistantRateLimit.minute=5",
                                                               "--set", "kongPlugins.assistantRateLimit.hour=50"])
    cfg = next((d.get("config", {}) for d in tuned if d.get("kind") == "KongPlugin" and d.get("plugin") == "rate-limiting"), {})
    if (cfg.get("minute"), cfg.get("hour")) != (5, 50):
        failures.append(f"assistantRateLimit.minute/hour do not reach the plugin: {cfg}")

    no_gateway = render("all-components-values.yaml", PLUGINS_ON + ["--set", "kongPlugins.assistantRateLimit.enabled=true",
                                                                    "--set", "gatewayApi.enabled=false"])
    if any(d.get("kind") == "HTTPRoute" and d["metadata"]["name"].endswith("-assistant") for d in no_gateway):
        failures.append("the assistant HTTPRoute renders without gatewayApi.enabled")


def main() -> int:
    failures: list[str] = []

    default_docs = render("default-values.yaml", [])
    kong = [d for d in default_docs if "Kong" in (d.get("kind") or "")]
    if kong:
        failures.append(f"default values render Kong objects {sorted(d['metadata']['name'] for d in kong)}; keep plugin blocks default-off")
    if any(d.get("kind") == "HTTPRoute" for d in default_docs):
        failures.append("default values render an HTTPRoute; routes must be default-off")

    docs = render("all-components-values.yaml", PLUGINS_ON)
    plugins = {d["metadata"]["name"]: d for d in docs if d.get("kind") == "KongPlugin"}
    routes = [d for d in docs if d.get("kind") == "HTTPRoute"]
    if not routes:
        failures.append("the all-components render has no HTTPRoute at all")
    if not plugins:
        failures.append("the enabled render contains no KongPlugin at all")
    mcp_routes = [r for r in routes if r["metadata"]["name"].endswith("-mcp")]
    if not mcp_routes:
        failures.append("the all-components render has no MCP route: the Agent Router contract would go untested")
    for r in mcp_routes:
        name = r["metadata"]["name"]
        kong_ann = [k for k in (r.get("metadata", {}).get("annotations") or {}) if k.startswith("konghq.com")]
        if kong_ann:
            failures.append(f"MCP route {name} carries Kong annotations {kong_ann}; it is served by the Agent Router")
        for ref in r["spec"].get("parentRefs", []):
            if (ref.get("name"), ref.get("namespace")) != ("agent-router", "envoy-gateway-system"):
                failures.append(f"MCP route {name} attaches to {ref.get('namespace')}/{ref.get('name')}, expected envoy-gateway-system/agent-router")
    a2a_routes = [r for r in routes if r["metadata"]["name"].endswith("-a2a")]
    if not a2a_routes:
        failures.append("the all-components render has no A2A route: the Agent Router contract would go untested")
    for r in a2a_routes:
        name = r["metadata"]["name"]
        kong_ann = [k for k in (r.get("metadata", {}).get("annotations") or {}) if k.startswith("konghq.com")]
        if kong_ann:
            failures.append(f"A2A route {name} carries Kong annotations {kong_ann}; it is served by the Agent Router")
        for ref in r["spec"].get("parentRefs", []):
            if (ref.get("name"), ref.get("namespace")) != ("agent-router", "envoy-gateway-system"):
                failures.append(f"A2A route {name} attaches to {ref.get('namespace')}/{ref.get('name')}, expected envoy-gateway-system/agent-router")
        for rule in r.get("spec", {}).get("rules", []):
            for f in rule.get("filters", []):
                target = f.get("urlRewrite", {}).get("path", {}).get("replacePrefixMatch")
                if f.get("type") == "URLRewrite" and target != "/":
                    failures.append(f"A2A route {name} rewrites to {target!r}, expected '/'")
    # Kong plugin contract: the routes Kong serves (api, reports) only.
    routes = [r for r in routes if r not in mcp_routes and r not in a2a_routes]
    for r in routes:
        ann = (r.get("metadata", {}).get("annotations") or {}).get("konghq.com/plugins")
        if not ann:
            failures.append(f"HTTPRoute {r['metadata']['name']} has no konghq.com/plugins annotation")
            continue
        for name in ann.split(","):
            if name not in plugins:
                failures.append(f"HTTPRoute {r['metadata']['name']} references plugin '{name}' that the chart does not render")

    for name, p in plugins.items():
        if p.get("plugin", "") in FORBIDDEN_PLUGINS:
            failures.append(f"KongPlugin {name} is '{p['plugin']}': authentication/authorization plugins are forbidden at the gateway")

    for r in routes + mcp_routes:
        name = r["metadata"]["name"]
        for rule in r.get("spec", {}).get("rules", []):
            for f in rule.get("filters", []):
                if f.get("type") == "URLRewrite":
                    target = f["urlRewrite"]["path"].get("replacePrefixMatch")
                    if name.endswith("-mcp") and target != "/mcp":
                        failures.append(f"MCP route {name} rewrites to {target!r}, expected '/mcp'")
                    if name.endswith("-reports") and target != "/reports":
                        failures.append(f"reports route {name} rewrites to {target!r}, expected '/reports'")

    cors = [p for p in plugins.values() if p.get("plugin") == "cors"]
    for p in cors:
        cfg = p.get("config", {})
        for header in ("Idempotency-Key", "If-Match"):
            if header not in cfg.get("headers", []):
                failures.append(f"cors plugin does not allow the {header} request header")
        for header in ("ETag", "Idempotency-Replayed", "Mcp-Session-Id"):
            if header not in cfg.get("exposed_headers", []):
                failures.append(f"cors plugin does not expose the {header} response header")
        if "*" in cfg.get("origins", []):
            failures.append("cors plugin allows origin '*'; use the exact origin")
    if not cors:
        failures.append("the enabled render contains no cors KongPlugin")
    for header in ("Retry-After",):
        for p in cors:
            if header not in p.get("config", {}).get("exposed_headers", []):
                failures.append(f"cors plugin does not expose the {header} response header (the assistant's 429)")

    check_assistant_rate_limit(failures)

    if failures:
        print("FAIL: storefront-bff chart Kong-config contract")
        for f in failures:
            print(f"  - {f}")
        return 1
    print(f"PASS: {len(routes)} Kong HTTPRoutes annotated, {len(mcp_routes)} MCP and {len(a2a_routes)} A2A route on the Agent Router without Kong annotations, "
          f"{len(plugins)} KongPlugins, no auth plugin, defaults are a no-op")
    return 0


if __name__ == "__main__":
    sys.exit(main())
