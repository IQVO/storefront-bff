#!/usr/bin/env python3
"""Assert this chart's Service selectors isolate each component.

Why this exists (fleet-wide): `app.kubernetes.io/name` + `instance` are identical
on every pod a release creates. A Service that selects on those two alone selects
ALL of them, which turns into a wrong answer the day a second component is added.
Every Deployment here carries `app.kubernetes.io/component` in selector.matchLabels
and its pod labels, and every Service selects on it, so each Service selects
EXACTLY ONE Deployment. This test fails if that ever stops being true.

storefront-bff has the api component (the storefront edge /api/storefront, a
stateless backend-for-frontend composing six upstreams over REST) and, default
OFF, the mcp component (cmd/mcp, ADR 0008). There is no frontend: the chart
renders nothing for binaries that do not exist. The checks run with every
optional template (HPA, Ingress, HTTPRoute) enabled together, with and without
the mcp component.

Run: python3 charts/storefront-bff/tests/test_service_selectors.py
Needs: helm, PyYAML.
"""

from __future__ import annotations

import subprocess
import sys
from pathlib import Path

CHART_DIR = Path(__file__).resolve().parents[1]
RELEASE = "storefront-bff"

# Dummy upstreams, never dialled: the chart refuses to render without all six
# (cmd/api exits at boot naming every missing one).
UPSTREAMS = {
    "productDiscoveryUrl": "http://product-discovery.example.invalid",
    "deliveryPromiseUrl": "http://delivery-promise.example.invalid",
    "shoppingCartUrl": "http://shopping-cart.example.invalid",
    "checkoutUrl": "http://checkout.example.invalid",
    "customerOrderingUrl": "http://customer-ordering.example.invalid",
    "pricingUrl": "http://pricing.example.invalid",
}


def runtime(skip: str | None = None) -> list[str]:
    """The mandatory values, minus the one named by skip (an upstream key)."""
    args: list[str] = []
    for key, value in UPSTREAMS.items():
        if skip != key:
            args += ["--set", f"config.{key}={value}"]
    return args


BASE = runtime()
ENABLE_EVERYTHING = BASE + [
    "--set", "autoscaling.api.enabled=true",
    "--set", "gatewayApi.enabled=true",
    "--set", "ingress.enabled=true",
    "--set", "config.cookieSecure=true",
    "--set", "config.budgetQueryMs=3000",
    "--set", "config.budgetCommandMs=6000",
    "--set", "config.budgetConfirmMs=20000",
    "--set", "config.shutdownDrainDelay=5s",
    "--set", "config.budgetAssistantTurnMs=20000",
    "--set", "assistant.mode=llm",
    "--set", "assistant.maxToolCalls=6",
    "--set", "assistant.dailyTokenBudget=500000",
    "--set", "assistant.llm.model=claude-sonnet-4-5",
    "--set", "assistant.llm.baseUrl=https://llm.example.invalid",
    "--set", "assistant.llm.existingSecret=storefront-bff-llm",
]

# The mcp component on, with its Agent Router route (the parentRef is the
# platform's anchor value; the chart has no fallback to the Kong one).
MCP_ON = [
    "--set", "mcp.enabled=true",
    "--set", "mcp.storefrontWebUrl=https://shop.example.invalid",
    "--set", "mcp.route.enabled=true",
    "--set", "mcp.route.parentRefs[0].name=agent-router",
    "--set", "mcp.route.parentRefs[0].namespace=envoy-gateway-system",
]
MCP = f"{RELEASE}-mcp"

# The a2a component on (cmd/a2a, ADR 0009), with its Agent Router route.
A2A_ON = [
    "--set", "a2a.enabled=true",
    "--set", "a2a.storefrontWebUrl=https://shop.example.invalid",
    "--set", "a2a.route.enabled=true",
    "--set", "a2a.route.parentRefs[0].name=agent-router",
    "--set", "a2a.route.parentRefs[0].namespace=envoy-gateway-system",
]
A2A = f"{RELEASE}-a2a"

# Every variable cmd/a2a reads (cmd/a2a, internal/config/a2a.go and the shared upstream
# and budget variables), each with a dedicated chart value (or the Service DNS default).
A2A_ENV = (
    "A2A_ADDR", "A2A_AGENT_URL", "STOREFRONT_WEB_URL",
    "PRODUCT_DISCOVERY_URL", "DELIVERY_PROMISE_URL", "SHOPPING_CART_URL",
    "CHECKOUT_URL", "CUSTOMER_ORDERING_URL", "PRICING_URL",
)

# Every variable cmd/mcp reads (cmd/mcp, internal/config/mcp.go and the shared
# upstream and budget variables), each with a dedicated chart value.
MCP_ENV = (
    "MCP_ADDR", "STOREFRONT_WEB_URL",
    "PRODUCT_DISCOVERY_URL", "DELIVERY_PROMISE_URL", "SHOPPING_CART_URL",
    "CHECKOUT_URL", "CUSTOMER_ORDERING_URL", "PRICING_URL",
)

# Every variable cmd/api reads (internal/config/config.go), with a dedicated
# chart value. No DATABASE_URL, no KAFKA_BROKERS: state rides in the shopper's
# cookie and the upstreams are plain REST.
API_ENV = (
    "PORT", "COOKIE_SECURE",
    "PRODUCT_DISCOVERY_URL", "DELIVERY_PROMISE_URL", "SHOPPING_CART_URL",
    "CHECKOUT_URL", "CUSTOMER_ORDERING_URL", "PRICING_URL",
    "BUDGET_QUERY_MS", "BUDGET_COMMAND_MS", "BUDGET_CONFIRM_MS",
    # The shopping assistant (internal/config/assistant.go, docs/adr/0010).
    "BUDGET_ASSISTANT_TURN_MS", "ASSISTANT_REASONER", "ASSISTANT_MAX_TOOL_CALLS",
    "ASSISTANT_DAILY_TOKEN_BUDGET", "LLM_MODEL", "LLM_BASE_URL", "ANTHROPIC_API_KEY",
)


def helm_template(extra_args: list[str]) -> subprocess.CompletedProcess:
    return subprocess.run(
        ["helm", "template", RELEASE, str(CHART_DIR), *extra_args],
        capture_output=True, text=True,
    )


def render(extra_args: list[str]) -> list[dict]:
    result = helm_template(extra_args)
    if result.returncode != 0:
        raise SystemExit(f"FAIL: helm template {' '.join(extra_args)}:\n{result.stderr}")
    try:
        import yaml  # type: ignore
    except ModuleNotFoundError:  # pragma: no cover - environment guard
        print("SKIP: PyYAML not available; cannot assert selectors", file=sys.stderr)
        raise SystemExit(0)
    return [d for d in yaml.safe_load_all(result.stdout) if d]


def selector_of(doc: dict) -> dict:
    return doc.get("spec", {}).get("selector") or {}


def pod_labels_of(doc: dict) -> dict:
    return doc.get("spec", {}).get("template", {}).get("metadata", {}).get("labels") or {}


def matches(selector: dict, labels: dict) -> bool:
    return bool(selector) and all(labels.get(k) == v for k, v in selector.items())


def env_of(dep: dict) -> list[dict]:
    return dep["spec"]["template"]["spec"]["containers"][0].get("env", [])


def env_names(dep: dict) -> list[str]:
    return [e["name"] for e in env_of(dep)]


def env_value(dep: dict, name: str) -> str | None:
    return next((e.get("value") for e in env_of(dep) if e["name"] == name), None)


def check_components(docs: list[dict], failures: list[str], with_mcp: bool = False, with_a2a: bool = False) -> None:
    services = {d["metadata"]["name"]: d for d in docs if d.get("kind") == "Service"}
    deployments = {d["metadata"]["name"]: d for d in docs if d.get("kind") == "Deployment"}

    expected = {RELEASE} | ({MCP} if with_mcp else set()) | ({A2A} if with_a2a else set())
    if set(deployments) != expected:
        failures.append(f"the chart has exactly the Deployments {sorted(expected)}, rendered: {sorted(deployments)}")
    if set(services) != expected:
        failures.append(f"the chart has exactly the Services {sorted(expected)}, rendered: {sorted(services)}")
    if RELEASE not in services:
        failures.append("the api Service was not rendered")
    elif selector_of(services[RELEASE]).get("app.kubernetes.io/component") != "api":
        failures.append("the api Service selector must pin component=api")

    # Every Deployment's own selector must pin a component too, and be
    # satisfied by its pod labels.
    for name, dep in deployments.items():
        match_labels = dep["spec"]["selector"].get("matchLabels") or {}
        if "app.kubernetes.io/component" not in match_labels:
            failures.append(f"Deployment {name} selector.matchLabels lacks app.kubernetes.io/component")
        if not matches(match_labels, pod_labels_of(dep)):
            failures.append(f"Deployment {name} pod labels do not satisfy its own selector")

    # The real invariant: each Service selects exactly one Deployment.
    for svc_name, svc in services.items():
        sel = selector_of(svc)
        hit = [d for d, dep in deployments.items() if matches(sel, pod_labels_of(dep))]
        if len(hit) != 1:
            failures.append(f"Service {svc_name} selects {len(hit)} Deployments {sorted(hit)}; expected exactly 1")

    # Ingress and the api HTTPRoute route to the api Service only; the mcp
    # HTTPRoute to the mcp Service only; the HPA owns the api replicas.
    for d in docs:
        if d.get("kind") == "Ingress":
            backends = {p["backend"]["service"]["name"] for r in d["spec"]["rules"] for p in r["http"]["paths"]}
            if backends != {RELEASE}:
                failures.append(f"the Ingress must route to the api Service only, got {sorted(backends)}")
        if d.get("kind") == "HTTPRoute":
            backends = {b["name"] for r in d["spec"]["rules"] for b in r["backendRefs"]}
            want = {d["metadata"]["name"]} if d["metadata"]["name"] in (MCP, A2A) else {RELEASE}
            if backends != want:
                failures.append(f"the HTTPRoute {d['metadata']['name']} must route to {sorted(want)} only, got {sorted(backends)}")
    if with_mcp:
        check_mcp(docs, services, deployments, failures)
    if with_a2a:
        check_a2a(docs, services, deployments, failures)
    hpa = next((d for d in docs if d.get("kind") == "HorizontalPodAutoscaler"), None)
    if hpa is None or hpa["spec"]["scaleTargetRef"]["name"] != RELEASE:
        failures.append("the api HPA was not rendered (or does not scale the api Deployment)")
    elif "replicas" in deployments.get(RELEASE, {}).get("spec", {}):
        failures.append("the api Deployment must omit replicas when its HPA owns them")

    api = deployments.get(RELEASE)
    if api is None:
        failures.append("the api Deployment was not rendered")
        return
    api_env = env_names(api)
    for want in API_ENV:
        if want not in api_env:
            failures.append(f"the api Deployment does not render {want} from its dedicated value")
    duplicates = sorted({n for n in api_env if api_env.count(n) > 1})
    if duplicates:
        failures.append(f"the api Deployment renders env vars twice: {duplicates}")
    key_ref = next((e.get("valueFrom", {}).get("secretKeyRef") for e in env_of(api) if e.get("name") == "ANTHROPIC_API_KEY"), None)
    if key_ref != {"name": "storefront-bff-llm", "key": "ANTHROPIC_API_KEY"}:
        failures.append(f"ANTHROPIC_API_KEY must be a secretKeyRef to the existing Secret, got {key_ref!r}")
    for name, want in (("COOKIE_SECURE", "true"), ("BUDGET_QUERY_MS", "3000"),
                       ("BUDGET_COMMAND_MS", "6000"), ("BUDGET_CONFIRM_MS", "20000"),
                       ("BUDGET_ASSISTANT_TURN_MS", "20000"), ("ASSISTANT_REASONER", "llm"),
                       ("ASSISTANT_MAX_TOOL_CALLS", "6"), ("ASSISTANT_DAILY_TOKEN_BUDGET", "500000")):
        if env_value(api, name) != want:
            failures.append(f"the api Deployment renders {name}={env_value(api, name)!r}, want {want!r}")


def check_mcp(docs: list[dict], services: dict, deployments: dict, failures: list[str]) -> None:
    """The mcp component: its Service selects only its own Deployment, its pods run /app/mcp with the env cmd/mcp
    reads (and no cookie, port, database or broker variable), and its route is the Agent Router's."""
    if MCP not in services or MCP not in deployments:
        failures.append("the mcp Service and Deployment were not rendered")
        return
    if selector_of(services[MCP]).get("app.kubernetes.io/component") != "mcp":
        failures.append("the mcp Service selector must pin component=mcp")
    if matches(selector_of(services[RELEASE]), pod_labels_of(deployments[MCP])):
        failures.append("the api Service selects the mcp pods")
    if matches(selector_of(services[MCP]), pod_labels_of(deployments[RELEASE])):
        failures.append("the mcp Service selects the api pods")
    container = deployments[MCP]["spec"]["template"]["spec"]["containers"][0]
    if container.get("command") != ["/app/mcp"]:
        failures.append(f"the mcp container must run /app/mcp, got {container.get('command')!r}")
    env = env_names(deployments[MCP])
    for want in MCP_ENV:
        if want not in env:
            failures.append(f"the mcp Deployment does not render {want}")
    for forbidden in ("PORT", "COOKIE_SECURE", "DATABASE_URL", "KAFKA_BROKERS"):
        if forbidden in env:
            failures.append(f"the mcp Deployment renders {forbidden}, which cmd/mcp does not read")
    if env_value(deployments[MCP], "STOREFRONT_WEB_URL") != "https://shop.example.invalid":
        failures.append("STOREFRONT_WEB_URL is not rendered from mcp.storefrontWebUrl")
    route = next((d for d in docs if d.get("kind") == "HTTPRoute" and d["metadata"]["name"] == MCP), None)
    if route is None:
        failures.append("the mcp HTTPRoute was not rendered")
    elif (route["metadata"].get("annotations") or {}):
        failures.append(f"the mcp route carries annotations {sorted(route['metadata']['annotations'])}: it is served by the Agent Router, not Kong")


def check_a2a(docs: list[dict], services: dict, deployments: dict, failures: list[str]) -> None:
    """The a2a component: its Service selects only its own Deployment, its pods run /app/a2a with the env cmd/a2a
    reads (and no cookie, port, database, broker or peer-agent variable), its Agent Card URL is absolute, and its
    route is the Agent Router's."""
    if A2A not in services or A2A not in deployments:
        failures.append("the a2a Service and Deployment were not rendered")
        return
    if selector_of(services[A2A]).get("app.kubernetes.io/component") != "a2a":
        failures.append("the a2a Service selector must pin component=a2a")
    for other in (RELEASE, MCP):
        if other in services and matches(selector_of(services[other]), pod_labels_of(deployments[A2A])):
            failures.append(f"the {other} Service selects the a2a pods")
        if other in deployments and matches(selector_of(services[A2A]), pod_labels_of(deployments[other])):
            failures.append(f"the a2a Service selects the {other} pods")
    container = deployments[A2A]["spec"]["template"]["spec"]["containers"][0]
    if container.get("command") != ["/app/a2a"]:
        failures.append(f"the a2a container must run /app/a2a, got {container.get('command')!r}")
    env = env_names(deployments[A2A])
    for want in A2A_ENV:
        if want not in env:
            failures.append(f"the a2a Deployment does not render {want}")
    for forbidden in ("PORT", "COOKIE_SECURE", "DATABASE_URL", "MIGRATIONS_DATABASE_URL", "KAFKA_BROKERS", "MCP_ADDR"):
        if forbidden in env:
            failures.append(f"the a2a Deployment renders {forbidden}, which cmd/a2a does not read")
    if [n for n in env if n.endswith("_A2A_URL")]:
        failures.append("the a2a Deployment renders a peer-agent URL: this agent calls no sibling agent")
    if env_value(deployments[A2A], "STOREFRONT_WEB_URL") != "https://shop.example.invalid":
        failures.append("STOREFRONT_WEB_URL is not rendered from a2a.storefrontWebUrl")
    if env_value(deployments[A2A], "A2A_AGENT_URL") != f"http://{A2A}.default.svc.cluster.local:8093/":
        failures.append(f"A2A_AGENT_URL must default to the in-cluster Service DNS, got {env_value(deployments[A2A], 'A2A_AGENT_URL')!r}")
    route = next((d for d in docs if d.get("kind") == "HTTPRoute" and d["metadata"]["name"] == A2A), None)
    if route is None:
        failures.append("the a2a HTTPRoute was not rendered")
    elif (route["metadata"].get("annotations") or {}):
        failures.append(f"the a2a route carries annotations {sorted(route['metadata']['annotations'])}: it is served by the Agent Router, not Kong")


def check_refusals(failures: list[str]) -> None:
    cases: list[tuple[str, list[str], str]] = [
        ("a *_MODE through extraEnv",
         BASE + ["--set", "extraEnv[0].name=CACHE_MODE", "--set", "extraEnv[0].value=permissive"], "extraEnv sets CACHE_MODE"),
        ("a chart-owned variable through extraEnv",
         BASE + ["--set", "extraEnv[0].name=PORT", "--set", "extraEnv[0].value=9090"], "extraEnv sets PORT"),
        ("a chart-owned upstream through extraEnv",
         BASE + ["--set", "extraEnv[0].name=CHECKOUT_URL", "--set", "extraEnv[0].value=x"], "extraEnv sets CHECKOUT_URL"),
        ("a grace period under the shutdown bound", BASE + ["--set", "terminationGracePeriodSeconds=19"], "terminationGracePeriodSeconds"),
        ("a grace period equal to the shutdown bound", BASE + ["--set", "terminationGracePeriodSeconds=20"], "must exceed 20"),
        ("a port on another port than the container's", BASE + ["--set", "config.port=9090"], "config.port"),
        ("a drain delay the chart cannot size", BASE + ["--set", "config.shutdownDrainDelay=soon"], "config.shutdownDrainDelay"),
        ("a non-positive budget", BASE + ["--set", "config.budgetQueryMs=0"], "config.budgetQueryMs"),
        ("the assistant in llm mode without the key's Secret", BASE + ["--set", "assistant.mode=llm"], "assistant.llm.existingSecret"),
        ("an unknown assistant mode", BASE + ["--set", "assistant.mode=off"], "assistant.mode"),
        ("an assistant tool-call budget off 1..32", BASE + ["--set", "assistant.maxToolCalls=0"], "assistant.maxToolCalls"),
        ("an assistant daily token budget under 1", BASE + ["--set", "assistant.dailyTokenBudget=0"], "assistant.dailyTokenBudget"),
        ("the model API key through extraEnv", BASE + ["--set", "extraEnv[0].name=ANTHROPIC_API_KEY", "--set", "extraEnv[0].value=k"], "extraEnv sets ANTHROPIC_API_KEY"),
    ]
    cases += [
        ("mcp enabled without STOREFRONT_WEB_URL", BASE + ["--set", "mcp.enabled=true"], "mcp.storefrontWebUrl"),
        ("mcp enabled with a relative STOREFRONT_WEB_URL", BASE + ["--set", "mcp.enabled=true", "--set", "mcp.storefrontWebUrl=/store"], "mcp.storefrontWebUrl"),
        ("an mcp route without the Agent Router parentRef", BASE + ["--set", "mcp.enabled=true", "--set", "mcp.storefrontWebUrl=https://s.example", "--set", "mcp.route.enabled=true"], "agent-router"),
        ("a chart-owned variable through mcp.extraEnv", BASE + MCP_ON + ["--set", "mcp.extraEnv[0].name=STOREFRONT_WEB_URL", "--set", "mcp.extraEnv[0].value=x"], "mcp.extraEnv sets STOREFRONT_WEB_URL"),
    ]
    cases += [
        ("a2a enabled without STOREFRONT_WEB_URL", BASE + ["--set", "a2a.enabled=true"], "a2a.storefrontWebUrl"),
        ("a2a enabled with a relative STOREFRONT_WEB_URL", BASE + ["--set", "a2a.enabled=true", "--set", "a2a.storefrontWebUrl=/store"], "a2a.storefrontWebUrl"),
        ("a2a enabled with a relative agent URL", BASE + A2A_ON + ["--set", "a2a.agentUrl=/a2a"], "a2a.agentUrl"),
        ("an a2a route without the Agent Router parentRef", BASE + ["--set", "a2a.enabled=true", "--set", "a2a.storefrontWebUrl=https://s.example", "--set", "a2a.route.enabled=true"], "agent-router"),
        ("an a2a listen address off the container port", BASE + A2A_ON + ["--set", "a2a.httpAddr=:9999"], "a2a.httpAddr"),
        ("a chart-owned variable through a2a.extraEnv", BASE + A2A_ON + ["--set", "a2a.extraEnv[0].name=A2A_AGENT_URL", "--set", "a2a.extraEnv[0].value=x"], "a2a.extraEnv sets A2A_AGENT_URL"),
        ("a *_MODE through a2a.extraEnv", BASE + A2A_ON + ["--set", "a2a.extraEnv[0].name=AUTH_MODE", "--set", "a2a.extraEnv[0].value=off"], "a2a.extraEnv sets AUTH_MODE"),
    ]
    for key in UPSTREAMS:
        cases.append((f"without config.{key}", runtime(key), f"config.{key}"))
    for label, args, needle in cases:
        result = helm_template(args)
        if result.returncode == 0 or needle not in result.stderr:
            failures.append(f"chart rendered (or failed for another reason) {label}")


def main() -> int:
    failures: list[str] = []

    check_components(render(ENABLE_EVERYTHING), failures)
    check_components(render(ENABLE_EVERYTHING + MCP_ON), failures, with_mcp=True)
    check_components(render(ENABLE_EVERYTHING + A2A_ON), failures, with_a2a=True)
    check_components(render(ENABLE_EVERYTHING + MCP_ON + A2A_ON), failures, with_mcp=True, with_a2a=True)

    # Default values must not deploy an HPA or a route, nor any optional env.
    defaults = render(BASE)
    stray = [d["kind"] for d in defaults if d.get("kind") in {"HorizontalPodAutoscaler", "Ingress", "HTTPRoute", "Secret"}]
    if any(d["metadata"]["name"] in (MCP, A2A) for d in defaults if d.get("kind") in {"Deployment", "Service"}):
        stray.append("the mcp or a2a component")
    if stray:
        failures.append(f"optional templates rendered with default values: {stray}")
    dep = next(d for d in defaults if d.get("kind") == "Deployment")
    names = env_names(dep)
    off = {"BUDGET_QUERY_MS", "BUDGET_COMMAND_MS", "BUDGET_CONFIRM_MS", "BUDGET_ASSISTANT_TURN_MS", "ASSISTANT_REASONER",
           "ASSISTANT_MAX_TOOL_CALLS", "ASSISTANT_DAILY_TOKEN_BUDGET", "LLM_MODEL", "LLM_BASE_URL", "ANTHROPIC_API_KEY"}
    if off & set(names):
        failures.append(f"these must be off with default values: {sorted(off & set(names))}")
    for want in ("PORT", "COOKIE_SECURE", *[e for e in API_ENV if e.endswith("_URL") and e != "LLM_BASE_URL"]):
        if want not in names:
            failures.append(f"{want} is mandatory and must always be rendered")
    # The chart defaults COOKIE_SECURE to false (kind serves plain HTTP); the
    # binary defaults to true.
    if env_value(dep, "COOKIE_SECURE") != "false":
        failures.append(f"COOKIE_SECURE must default to false in the chart, got {env_value(dep, 'COOKIE_SECURE')!r}")

    check_refusals(failures)

    if failures:
        for f in failures:
            print(f"FAIL: {f}")
        return 1

    print("PASS: every Service selects exactly one Deployment (the api; the mcp component only when enabled, with its own "
          "env, /app/mcp and an annotation-free Agent Router route; the a2a component likewise with /app/a2a); the HPA, Ingress and HTTPRoute are off by default "
          "and route to their own Service only; every cmd/api env var has a dedicated value; the chart refuses to render without "
          "any of the six upstream base URLs, with a *_MODE or a chart-owned variable in extraEnv, with a grace period "
          "that does not exceed the shutdown bound, with a port off the container port, or with a non-positive budget")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
