#!/usr/bin/env bash
# Chart render assertions for shopping-cart: Postgres and Kafka are the only
# runtime, so the mandatory configuration has no silent default, no *_MODE is
# ever rendered, the three consumer group ids are stable chart values, the pod
# is hardened and has room to shut down, and the env cmd/api reads is the env
# the chart renders. The optional a2a component (cmd/a2a, ADR 0006) and the
# optional mcp component (cmd/mcp, ADR 0009) are read-only: off by default, and
# they render no Kafka, outbox, consumer or delivery-promise variable.
# Run: bash charts/shopping-cart/tests/render_test.sh   (needs helm)
set -euo pipefail

chart_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
repo_dir="$(cd "$chart_dir/../.." && pwd)"
release=shopping-cart
# Dummy values, no password: the chart refuses to render without a database
# source, Kafka brokers, the delivery-promise URL and the three consumer
# groups. None is ever dialled.
groups=(offerAvailabilityConsumerGroup:shopping-cart-offer-availability
  pricingConsumerGroup:shopping-cart-pricing
  checkoutConsumerGroup:shopping-cart-checkout)
base=(--set database.url=postgres://u@example.invalid:5432/db
  --set kafka.brokers=kafka.example.invalid:9092
  --set deliveryPromise.url=http://delivery-promise.example.invalid:8080)
for g in "${groups[@]}"; do base+=(--set "config.${g%%:*}=${g#*:}"); done
# Every optional value set, so every env var cmd/api can read is rendered.
everything=(--set config.cartCurrency=USD --set config.abandonSweepInterval=30m
  --set config.purgeSweepInterval=3h --set config.idempotencyPurgeInterval=20m --set config.outboxRelayInterval=2s
  --set config.shutdownDrainDelay=5s --set deliveryPromise.timeout=3s
  --set database.migrationsUrl=postgres://u@example.invalid:5432/direct
  --set autoscaling.api.enabled=true --set ingress.enabled=true --set gatewayApi.enabled=true)

fail() { echo "FAIL: $*" >&2; exit 1; }
command -v helm >/dev/null || fail "helm is not installed"

configmap="$(helm template "$release" "$chart_dir" "${base[@]}" --show-only templates/configmap.yaml)"
api_deployment="$(helm template "$release" "$chart_dir" "${base[@]}" --show-only templates/deployment.yaml)"
configmap_name="$(awk '/^  name:/ {print $2; exit}' <<<"$configmap")"
[[ -n "$configmap_name" ]] || fail "could not read the ConfigMap name"

# Every non-secret config value is rendered into the chart ConfigMap, and the api
# Deployment -- the only workload -- must mount it with envFrom, or a value that
# is only in the ConfigMap silently does nothing.
grep -A3 'envFrom:' <<<"$api_deployment" | grep -q 'configMapRef:' \
  || fail "api Deployment does not mount the ConfigMap via envFrom"
grep -A3 'envFrom:' <<<"$api_deployment" | grep -q "name: $configmap_name" \
  || fail "api Deployment envFrom does not reference ConfigMap $configmap_name"
grep -q 'checksum/config:' <<<"$api_deployment" || fail "the pods must roll when the ConfigMap changes (checksum/config)"

# A tuned config.* value reaches the ConfigMap the api mounts and the container env.
tuned="$(helm template "$release" "$chart_dir" "${base[@]}" --set config.outboxRelayInterval=7s --set config.outboxMaxAttempts=5 \
  --set config.cartCurrency=EUR --set config.abandonSweepInterval=15m --set config.purgeSweepInterval=2h \
  --set deliveryPromise.timeout=3s --show-only templates/configmap.yaml)"
grep -q 'OUTBOX_RELAY_INTERVAL: "7s"' <<<"$tuned" || fail "config.outboxRelayInterval is not rendered into the ConfigMap"
grep -q 'OUTBOX_MAX_ATTEMPTS: "5"' <<<"$tuned" || fail "config.outboxMaxAttempts is not rendered into the ConfigMap"
grep -q 'CART_CURRENCY: "EUR"' <<<"$tuned" || fail "config.cartCurrency is not rendered into the ConfigMap"
grep -q 'ABANDON_SWEEP_INTERVAL: "15m"' <<<"$tuned" || fail "config.abandonSweepInterval is not rendered into the ConfigMap"
grep -q 'PURGE_SWEEP_INTERVAL: "2h"' <<<"$tuned" || fail "config.purgeSweepInterval is not rendered into the ConfigMap"
grep -q 'DELIVERY_PROMISE_TIMEOUT: "3s"' <<<"$tuned" || fail "deliveryPromise.timeout is not rendered into the ConfigMap"

# The relay attempt cap defaults to 20 and 0 (unlimited) is rendered as is.
grep -q 'OUTBOX_MAX_ATTEMPTS: "20"' <<<"$configmap" || fail "OUTBOX_MAX_ATTEMPTS must default to 20"
grep -A1 'name: OUTBOX_MAX_ATTEMPTS' <<<"$api_deployment" | grep -q 'value: "20"' \
  || fail "api Deployment does not set OUTBOX_MAX_ATTEMPTS"
unlimited="$(helm template "$release" "$chart_dir" "${base[@]}" --set config.outboxMaxAttempts=0 --show-only templates/configmap.yaml)"
grep -q 'OUTBOX_MAX_ATTEMPTS: "0"' <<<"$unlimited" || fail "config.outboxMaxAttempts=0 is not rendered"
zero_drain="$(helm template "$release" "$chart_dir" "${base[@]}" --set config.shutdownDrainDelay=0 --show-only templates/configmap.yaml)"
grep -q 'SHUTDOWN_DRAIN_DELAY: "0"' <<<"$zero_drain" || fail "config.shutdownDrainDelay=0 is not rendered"

# Chart vs binary: every env var cmd/api reads must be rendered into the
# Deployment when every optional value is set. The names come from the binary's
# own os.Getenv / getenv("...") / env("...") literals and from the consumer
# spec table's *_CONSUMER_GROUP literals (read through a variable), so a new
# variable in cmd/api fails this test until the chart renders it.
binary_env() {
  {
    grep -ohE '(Getenv|getenv|env)\("[A-Z][A-Z0-9_]*"' "$repo_dir"/cmd/api/*.go --exclude='*_test.go' | sed -E 's/.*\("//; s/"$//'
    grep -ohE '"[A-Z][A-Z0-9_]*_CONSUMER_GROUP"' "$repo_dir"/cmd/api/*.go --exclude='*_test.go' | tr -d '"'
  } | sort -u
}
# Word splitting is safe: the names are [A-Z0-9_] only (bash 3.2 has no mapfile).
# shellcheck disable=SC2207
api_vars=($(binary_env))
(( ${#api_vars[@]} >= 10 )) || fail "found only ${#api_vars[@]} env names in cmd/api; the scan is looking in the wrong place"
full_deployment="$(helm template "$release" "$chart_dir" "${base[@]}" "${everything[@]}" --show-only templates/deployment.yaml)"
for var in "${api_vars[@]}" DATABASE_URL MIGRATIONS_DATABASE_URL KAFKA_BROKERS DELIVERY_PROMISE_URL \
  OFFER_AVAILABILITY_CONSUMER_GROUP PRICING_CONSUMER_GROUP CHECKOUT_CONSUMER_GROUP \
  HTTP_ADDR LOG_LEVEL CART_CURRENCY ABANDON_SWEEP_INTERVAL PURGE_SWEEP_INTERVAL \
  OUTBOX_RELAY_INTERVAL OUTBOX_MAX_ATTEMPTS SHUTDOWN_DRAIN_DELAY DELIVERY_PROMISE_TIMEOUT; do
  grep -q "name: $var\$" <<<"$full_deployment" || fail "the api Deployment does not render $var, which cmd/api reads"
done

# Every key the ConfigMap renders is a variable cmd/api reads (no dead keys), and
# the ConfigMap never carries a DSN.
full_configmap="$(helm template "$release" "$chart_dir" "${base[@]}" "${everything[@]}" --show-only templates/configmap.yaml)"
api_known=" ${api_vars[*]} "
while read -r key; do
  [[ "$api_known" == *" $key "* ]] || fail "ConfigMap key $key is read by no binary"
done < <(awk '/^data:/ {d=1; next} d && /^  [A-Z]/ {sub(/:.*/, ""); sub(/^  /, ""); print}' <<<"$full_configmap")
if grep -qE '^  (MIGRATIONS_)?DATABASE_URL:' <<<"$full_configmap"; then fail "a DSN must never land in the ConfigMap"; fi

# The mandatory configuration is rendered from values.
env_value() { # env_value <rendered> <NAME>
  grep -A1 "name: $2\$" <<<"$1" | grep -m1 'value:' | sed -E 's/.*value: "?//; s/"$//'
}
[[ "$(env_value "$api_deployment" KAFKA_BROKERS)" == "kafka.example.invalid:9092" ]] || fail "KAFKA_BROKERS is not rendered from kafka.brokers"
grep -q '^  KAFKA_BROKERS: "kafka.example.invalid:9092"' <<<"$configmap" || fail "the ConfigMap does not carry KAFKA_BROKERS"
[[ "$(env_value "$api_deployment" DELIVERY_PROMISE_URL)" == "http://delivery-promise.example.invalid:8080" ]] \
  || fail "DELIVERY_PROMISE_URL is not rendered from deliveryPromise.url"
grep -q '^  DELIVERY_PROMISE_URL: "http://delivery-promise.example.invalid:8080"' <<<"$configmap" \
  || fail "the ConfigMap does not carry DELIVERY_PROMISE_URL"
for kv in 'OFFER_AVAILABILITY_CONSUMER_GROUP=shopping-cart-offer-availability' \
          'PRICING_CONSUMER_GROUP=shopping-cart-pricing' \
          'CHECKOUT_CONSUMER_GROUP=shopping-cart-checkout'; do
  [[ "$(env_value "$api_deployment" "${kv%%=*}")" == "${kv#*=}" ]] || fail "the api Deployment does not render $kv"
  grep -q "^  ${kv%%=*}: \"${kv#*=}\"" <<<"$configmap" || fail "the ConfigMap does not carry $kv"
done
# The group ids are stable: they do not change with the release name and are
# never derived from the pod name or the release.
other="$(helm template another-release "$chart_dir" "${base[@]}" --show-only templates/deployment.yaml)"
for kv in 'OFFER_AVAILABILITY_CONSUMER_GROUP=shopping-cart-offer-availability' \
          'PRICING_CONSUMER_GROUP=shopping-cart-pricing' \
          'CHECKOUT_CONSUMER_GROUP=shopping-cart-checkout'; do
  [[ "$(env_value "$other" "${kv%%=*}")" == "${kv#*=}" ]] || fail "${kv%%=*} must not depend on the release name"
done
if grep -E 'name: [A-Z_]*CONSUMER_GROUP$' -A3 <<<"$api_deployment" | grep -qE 'fieldRef|metadata.name|HOSTNAME'; then
  fail "a consumer group id must never come from the pod name"
fi

# DATABASE_URL comes from a Secret; MIGRATIONS_DATABASE_URL is optional.
grep -A4 'name: DATABASE_URL$' <<<"$api_deployment" | grep -q 'secretKeyRef:' || fail "DATABASE_URL must come from a Secret (secretKeyRef)"
grep -A6 'name: MIGRATIONS_DATABASE_URL$' <<<"$api_deployment" | grep -q 'secretKeyRef:' || fail "MIGRATIONS_DATABASE_URL must come from a Secret (secretKeyRef)"
grep -A6 'name: MIGRATIONS_DATABASE_URL$' <<<"$api_deployment" | grep -q 'optional: true' || fail "MIGRATIONS_DATABASE_URL must be optional: true"
grep -A6 'name: MIGRATIONS_DATABASE_URL$' <<<"$api_deployment" | grep -q 'key: MIGRATIONS_DATABASE_URL' \
  || fail "MIGRATIONS_DATABASE_URL must read database.migrationsExistingSecretKey"
existing="$(helm template "$release" "$chart_dir" --set database.existingSecret=my-db "${base[@]:2}" --show-only templates/deployment.yaml)"
grep -A4 'name: DATABASE_URL$' <<<"$existing" | grep -q 'name: my-db' || fail "database.existingSecret must be the DATABASE_URL Secret"
no_secret="$(helm template "$release" "$chart_dir" --set database.existingSecret=my-db "${base[@]:2}")"
if grep -q 'kind: Secret' <<<"$no_secret"; then fail "no Secret may be created when database.existingSecret is set"; fi
helm template "$release" "$chart_dir" "${base[@]}" "${everything[@]}" | grep -q 'kind: Secret' || fail "database.url must create the Secret"

# Pod hardening, probes, the image tag and shutdown room.
for want in 'runAsNonRoot: true' 'readOnlyRootFilesystem: true' 'allowPrivilegeEscalation: false' 'type: RuntimeDefault' 'path: /healthz' 'path: /readyz'; do
  grep -q -- "$want" <<<"$api_deployment" || fail "the api Deployment lacks '$want'"
done
grep -A2 'drop:' <<<"$api_deployment" | grep -q 'ALL' || fail "the api container must drop ALL capabilities"
grep -B1 -A3 'livenessProbe:' <<<"$api_deployment" | grep -q 'livenessProbe' && grep -A3 'livenessProbe:' <<<"$api_deployment" | grep -q '/healthz' \
  || fail "livenessProbe must be /healthz"
grep -A3 'readinessProbe:' <<<"$api_deployment" | grep -q '/readyz' || fail "readinessProbe must be /readyz"
grep -q 'image: "warehouse/shopping-cart:v0.1.0"' <<<"$api_deployment" \
  || fail "an empty image.tag must resolve to v<appVersion>, the tag the release job publishes"
grace="$(awk '/terminationGracePeriodSeconds:/ {print $2; exit}' <<<"$api_deployment")"
# SHUTDOWN_DRAIN_DELAY 5s + HTTP 10s + the three consumers and two sweeps 10s
# each (50s) + relay 10s = 75s.
(( grace > 75 )) || fail "terminationGracePeriodSeconds is $grace; it must exceed the binary's shutdown bounds (75s)"

# No *_MODE or in-memory/permissive wording anywhere in the render.
render_all="$(helm template "$release" "$chart_dir" "${base[@]}" "${everything[@]}")"
if grep -qE '(^|[^A-Z_])[A-Z]+_MODE\b' <<<"$render_all"; then fail "the render carries a *_MODE variable, which this service does not have"; fi
if grep -qiE 'in-memory|silently runs|permissive' <<<"$render_all"$'\n'"$(cat "$chart_dir/templates/NOTES.txt")"; then
  fail "the render or NOTES.txt mentions an in-memory / permissive mode"
fi

# Only the api component exists by default: one Deployment, one Service, no mcp, a2a or frontend.
for stray in mcp a2a frontend projector reports analytics; do
  if grep -qE "app.kubernetes.io/component: .*$stray" <<<"$render_all"; then fail "the chart must not render a $stray component"; fi
done
[[ "$(grep -c '^kind: Deployment' <<<"$render_all")" == 1 ]] || fail "exactly one Deployment (the api) must render"
[[ "$(grep -c '^kind: Service$' <<<"$render_all")" == 1 ]] || fail "exactly one Service (the api) must render"
for off in HorizontalPodAutoscaler Ingress HTTPRoute; do
  if grep -q "^kind: $off" <<<"$(helm template "$release" "$chart_dir" "${base[@]}")"; then fail "$off must be off by default"; fi
  grep -q "^kind: $off" <<<"$render_all" || fail "$off must render when enabled"
done

# --- the A2A agent (ADR 0006): read-only, same Postgres, port 8093 -----------------------
# Off by default: no a2a resource renders unless asked for.
if grep -q -- '-a2a' <<<"$(helm template "$release" "$chart_dir" "${base[@]}" "${everything[@]}")"; then
  fail "an a2a resource rendered with default values"
fi
a2a_args=(--set a2a.enabled=true --set config.cartCurrency=EUR)
a2a_dep="$(helm template "$release" "$chart_dir" "${base[@]}" "${a2a_args[@]}" --show-only templates/a2a-deployment.yaml)"
grep -A4 'name: DATABASE_URL$' <<<"$a2a_dep" | grep -q 'secretKeyRef:' || fail "the a2a DATABASE_URL must come from a Secret"
grep -A6 'name: MIGRATIONS_DATABASE_URL$' <<<"$a2a_dep" | grep -q 'optional: true' || fail "the a2a MIGRATIONS_DATABASE_URL must be an optional Secret key"
[[ "$(env_value "$a2a_dep" A2A_ADDR || true)" == ":8093" ]] || fail "the a2a agent must listen on :8093 (8080 is the api)"
grep -q 'command: \["/app/a2a"\]' <<<"$a2a_dep" || fail "the a2a Deployment must run /app/a2a"
grep -q 'app.kubernetes.io/component: a2a$' <<<"$a2a_dep" || fail "the a2a Deployment must carry component a2a"
# The Agent Card must advertise a dialable absolute URL: it defaults to the
# release's in-cluster Service DNS (namespace-derived, so pattern-match) and
# stays overridable.
a2a_url="$(env_value "$a2a_dep" A2A_AGENT_URL || true)" # a missing var must reach the fail message, not abort under set -e
[[ "$a2a_url" =~ ^http://[a-z0-9.-]+-a2a\.[a-z0-9-]+\.svc\.cluster\.local:8093/$ ]] || fail "A2A_AGENT_URL default is not the in-cluster Service DNS: $a2a_url"
a2a_override="$(helm template "$release" "$chart_dir" "${base[@]}" "${a2a_args[@]}" --set a2a.agentUrl=http://gw.example/api/a2a/shopping-cart/ --show-only templates/a2a-deployment.yaml)"
[[ "$(env_value "$a2a_override" A2A_AGENT_URL || true)" == "http://gw.example/api/a2a/shopping-cart/" ]] || fail "a2a.agentUrl does not override A2A_AGENT_URL"
# The estimate currency is the api's: both surfaces must answer the same estimate.
[[ "$(env_value "$a2a_dep" CART_CURRENCY || true)" == "EUR" ]] || fail "the a2a agent does not get CART_CURRENCY from config.cartCurrency"
# READ-ONLY: nothing of the write side, the event side or the delivery-promise
# client reaches the agent, and it does not mount the api ConfigMap that carries
# them.
for absent in KAFKA_BROKERS EVENT_PUBLISHER DELIVERY_PROMISE_URL DELIVERY_PROMISE_TIMEOUT OUTBOX_RELAY_INTERVAL OUTBOX_MAX_ATTEMPTS \
  ABANDON_SWEEP_INTERVAL PURGE_SWEEP_INTERVAL OFFER_AVAILABILITY_CONSUMER_GROUP PRICING_CONSUMER_GROUP CHECKOUT_CONSUMER_GROUP; do
  if grep -q "name: $absent\$" <<<"$a2a_dep"; then fail "the read-only a2a agent must not render $absent"; fi
done
if grep -q 'configMapRef:' <<<"$a2a_dep"; then fail "the a2a Deployment must not mount the api ConfigMap"; fi
# Pod hardening and probes.
for want in 'runAsNonRoot: true' 'readOnlyRootFilesystem: true' 'allowPrivilegeEscalation: false' 'type: RuntimeDefault' 'path: /healthz'; do
  grep -q -- "$want" <<<"$a2a_dep" || fail "the a2a Deployment lacks '$want'"
done
grep -A2 'drop:' <<<"$a2a_dep" | grep -q 'ALL' || fail "the a2a container must drop ALL capabilities"
if grep -q 'path: /readyz' <<<"$a2a_dep"; then fail "the a2a agent serves /healthz only, not /readyz"; fi
# Chart vs binary: every variable cmd/a2a reads, and every "<VAR> is required"
# boot error, is rendered. The regexes allow digits: A2A_AGENT_URL would
# otherwise be read as A_AGENT_URL and the check would fail for the wrong reason.
a2a_vars="$(grep -ohE '(Getenv|getenv|env)\("[A-Z][A-Z0-9_]*"' "$repo_dir"/cmd/a2a/*.go --exclude='*_test.go' | sed -E 's/.*\("//; s/"$//' | sort -u)"
a2a_required="$(grep -hoE 'errors.New\("[A-Z][A-Z0-9_]+ is required' "$repo_dir"/cmd/a2a/*.go --exclude='*_test.go' | sed -E 's/errors.New\("//; s/ is required//' | sort -u)"
[[ "$(wc -l <<<"$a2a_vars")" -ge 8 ]] || fail "found too few env names in cmd/a2a ($a2a_vars); the scan is looking in the wrong place"
[[ "$a2a_required" == *A2A_AGENT_URL* && "$a2a_required" == *DATABASE_URL* ]] || fail "the mandatory-env scan of cmd/a2a found '$a2a_required'"
for var in $a2a_vars $a2a_required; do
  grep -q "name: $var\$" <<<"$a2a_dep" || fail "the a2a Deployment does not render $var, which cmd/a2a reads"
done
# The otel switch is shared with the api.
if grep -q 'name: OTEL_' <<<"$(helm template "$release" "$chart_dir" "${base[@]}" "${a2a_args[@]}" --set otel.enabled=false --show-only templates/a2a-deployment.yaml)"; then
  fail "otel.enabled=false must render no OTEL_* env in the a2a Deployment"
fi
# The Service selects the a2a pods only; the api Service is unchanged.
a2a_svc="$(helm template "$release" "$chart_dir" "${base[@]}" "${a2a_args[@]}" --show-only templates/a2a-service.yaml)"
grep -q 'port: 8093' <<<"$a2a_svc" || fail "the a2a Service must expose 8093"
grep -A3 'selector:' <<<"$a2a_svc" | grep -q 'app.kubernetes.io/component: a2a' || fail "the a2a Service must select component a2a"
# The route: off unless asked for, rewrites /api/a2a/shopping-cart to /, no auth filter.
if helm template "$release" "$chart_dir" "${base[@]}" "${a2a_args[@]}" | grep -q '^kind: HTTPRoute'; then fail "the a2a HTTPRoute must be off by default"; fi
if helm template "$release" "$chart_dir" "${base[@]}" --set a2a.route.enabled=true | grep -q '^kind: HTTPRoute'; then fail "the a2a HTTPRoute must not render while a2a is disabled"; fi
a2a_route="$(helm template "$release" "$chart_dir" "${base[@]}" "${a2a_args[@]}" --set a2a.route.enabled=true --set 'a2a.route.parentRefs[0].name=warehouse-gateway' --set 'a2a.route.parentRefs[0].namespace=kong' --show-only templates/a2a-route.yaml)"
grep -q 'value: /api/a2a/shopping-cart$' <<<"$a2a_route" || fail "the a2a route must match /api/a2a/shopping-cart"
grep -q 'replacePrefixMatch: /$' <<<"$a2a_route" || fail "the a2a route must rewrite the prefix to /"
grep -q 'name: shopping-cart-a2a$' <<<"$a2a_route" || fail "the a2a route must target the a2a Service"
if grep -qiE 'auth|jwt|key-auth|ExtensionRef' <<<"$a2a_route"; then fail "the a2a route must carry no auth filter (fleet: unauthenticated)"; fi

# --- the MCP server (ADR 0009): read-only, same Postgres, port 8090 ----------------------
# Off by default: no mcp resource renders unless asked for.
if grep -q -- '-mcp' <<<"$(helm template "$release" "$chart_dir" "${base[@]}" "${everything[@]}")"; then
  fail "an mcp resource rendered with default values"
fi
mcp_args=(--set mcp.enabled=true --set config.cartCurrency=EUR)
mcp_dep="$(helm template "$release" "$chart_dir" "${base[@]}" "${mcp_args[@]}" --show-only templates/mcp-deployment.yaml)"
grep -A4 'name: DATABASE_URL$' <<<"$mcp_dep" | grep -q 'secretKeyRef:' || fail "the mcp DATABASE_URL must come from a Secret"
grep -A6 'name: MIGRATIONS_DATABASE_URL$' <<<"$mcp_dep" | grep -q 'optional: true' || fail "the mcp MIGRATIONS_DATABASE_URL must be an optional Secret key"
[[ "$(env_value "$mcp_dep" MCP_ADDR || true)" == ":8090" ]] || fail "the mcp server must listen on :8090 (8080 is the api, 8093 the a2a agent)"
grep -q 'command: \["/app/mcp"\]' <<<"$mcp_dep" || fail "the mcp Deployment must run /app/mcp"
grep -q 'app.kubernetes.io/component: mcp$' <<<"$mcp_dep" || fail "the mcp Deployment must carry component mcp"
# The estimate currency is the api's: every surface must answer the same estimate.
[[ "$(env_value "$mcp_dep" CART_CURRENCY || true)" == "EUR" ]] || fail "the mcp server does not get CART_CURRENCY from config.cartCurrency"
[[ "$(env_value "$mcp_dep" SERVICE_VERSION || true)" == "0.1.0" ]] || fail "the mcp SERVICE_VERSION must default to the image tag / appVersion, like the api"
[[ "$(env_value "$mcp_dep" OTEL_SERVICE_NAME || true)" == "shopping-cart-mcp" ]] || fail "the mcp component must export as <otel.serviceName>-mcp"
mcp_named="$(helm template "$release" "$chart_dir" "${base[@]}" "${mcp_args[@]}" --set otel.serviceName=cart --show-only templates/mcp-deployment.yaml)"
[[ "$(env_value "$mcp_named" OTEL_SERVICE_NAME || true)" == "cart-mcp" ]] || fail "the mcp service name must follow otel.serviceName"
# READ-ONLY: nothing of the write side, the event side or the delivery-promise
# client reaches the server, and it does not mount the api ConfigMap that carries
# them.
for absent in KAFKA_BROKERS EVENT_PUBLISHER DELIVERY_PROMISE_URL DELIVERY_PROMISE_TIMEOUT OUTBOX_RELAY_INTERVAL OUTBOX_MAX_ATTEMPTS \
  ABANDON_SWEEP_INTERVAL PURGE_SWEEP_INTERVAL OFFER_AVAILABILITY_CONSUMER_GROUP PRICING_CONSUMER_GROUP CHECKOUT_CONSUMER_GROUP HTTP_ADDR; do
  if grep -q "name: $absent\$" <<<"$mcp_dep"; then fail "the read-only mcp server must not render $absent"; fi
done
if grep -q 'configMapRef:' <<<"$mcp_dep"; then fail "the mcp Deployment must not mount the api ConfigMap"; fi
# Pod hardening and probes.
for want in 'runAsNonRoot: true' 'readOnlyRootFilesystem: true' 'allowPrivilegeEscalation: false' 'type: RuntimeDefault' 'path: /healthz'; do
  grep -q -- "$want" <<<"$mcp_dep" || fail "the mcp Deployment lacks '$want'"
done
grep -A2 'drop:' <<<"$mcp_dep" | grep -q 'ALL' || fail "the mcp container must drop ALL capabilities"
if grep -q 'path: /readyz' <<<"$mcp_dep"; then fail "the mcp server serves /healthz only, not /readyz"; fi
# Chart vs binary: every variable cmd/mcp reads, and every "<VAR> is required"
# boot error, is rendered, and every name the Deployment renders is one cmd/mcp reads.
mcp_vars="$(grep -ohE '(Getenv|getenv|env)\("[A-Z][A-Z0-9_]*"' "$repo_dir"/cmd/mcp/*.go --exclude='*_test.go' | sed -E 's/.*\("//; s/"$//' | sort -u)"
mcp_required="$(grep -hoE 'errors.New\("[A-Z][A-Z0-9_]+ is required' "$repo_dir"/cmd/mcp/*.go --exclude='*_test.go' | sed -E 's/errors.New\("//; s/ is required//' | sort -u)"
[[ "$(wc -l <<<"$mcp_vars")" -ge 7 ]] || fail "found too few env names in cmd/mcp ($mcp_vars); the scan is looking in the wrong place"
[[ "$mcp_required" == *DATABASE_URL* ]] || fail "the mandatory-env scan of cmd/mcp found '$mcp_required'"
mcp_full="$(helm template "$release" "$chart_dir" "${base[@]}" "${everything[@]}" "${mcp_args[@]}" --show-only templates/mcp-deployment.yaml)"
for var in $mcp_vars $mcp_required; do
  grep -q "name: $var\$" <<<"$mcp_full" || fail "the mcp Deployment does not render $var, which cmd/mcp reads"
done
# ENVIRONMENT is read by telemetry.Setup, not by a literal in cmd/mcp.
mcp_known=" $(tr '\n' ' ' <<<"$mcp_vars") ENVIRONMENT "
while read -r name; do
  [[ "$mcp_known" == *" $name "* ]] || fail "the mcp Deployment renders $name, which cmd/mcp does not read"
done < <(grep -oE '^ +- name: [A-Z][A-Z0-9_]+$' <<<"$mcp_full" | awk '{print $3}' | sort -u)
# The otel switch is shared with the api.
if grep -q 'name: OTEL_' <<<"$(helm template "$release" "$chart_dir" "${base[@]}" "${mcp_args[@]}" --set otel.enabled=false --show-only templates/mcp-deployment.yaml)"; then
  fail "otel.enabled=false must render no OTEL_* env in the mcp Deployment"
fi
# mcp.extraEnv reaches the mcp container only.
mcp_extra="$(helm template "$release" "$chart_dir" "${base[@]}" "${mcp_args[@]}" --set 'mcp.extraEnv[0].name=GOMEMLIMIT' --set 'mcp.extraEnv[0].value=200MiB' --show-only templates/mcp-deployment.yaml)"
[[ "$(env_value "$mcp_extra" GOMEMLIMIT || true)" == "200MiB" ]] || fail "mcp.extraEnv must reach the mcp container"
# The Service selects the mcp pods only; the api Service is unchanged.
mcp_svc="$(helm template "$release" "$chart_dir" "${base[@]}" "${mcp_args[@]}" --show-only templates/mcp-service.yaml)"
grep -q 'type: ClusterIP' <<<"$mcp_svc" || fail "the mcp Service must stay ClusterIP"
grep -q 'port: 8090' <<<"$mcp_svc" || fail "the mcp Service must expose 8090"
grep -A3 'selector:' <<<"$mcp_svc" | grep -q 'app.kubernetes.io/component: mcp' || fail "the mcp Service must select component mcp"
# The route: off unless asked for, rewrites /api/mcp/shopping-cart to /mcp, no auth filter.
if helm template "$release" "$chart_dir" "${base[@]}" "${mcp_args[@]}" | grep -q '^kind: HTTPRoute'; then fail "the mcp HTTPRoute must be off by default"; fi
if helm template "$release" "$chart_dir" "${base[@]}" --set mcp.route.enabled=true | grep -q '^kind: HTTPRoute'; then fail "the mcp HTTPRoute must not render while mcp is disabled"; fi
mcp_route="$(helm template "$release" "$chart_dir" "${base[@]}" "${mcp_args[@]}" --set mcp.route.enabled=true --set 'mcp.route.parentRefs[0].name=warehouse-gateway' --set 'mcp.route.parentRefs[0].namespace=kong' --show-only templates/mcp-route.yaml)"
grep -q 'value: /api/mcp/shopping-cart$' <<<"$mcp_route" || fail "the mcp route must match /api/mcp/shopping-cart"
grep -q 'replacePrefixMatch: /mcp$' <<<"$mcp_route" || fail "the mcp route must rewrite the prefix to /mcp"
grep -q 'name: shopping-cart-mcp$' <<<"$mcp_route" || fail "the mcp route must target the mcp Service"
if grep -qiE 'auth|jwt|key-auth|ExtensionRef' <<<"$mcp_route"; then fail "the mcp route must carry no auth filter (fleet: unauthenticated)"; fi

# --- refusals: the mandatory values name themselves ---------------------------------
expect_refusal() { # expect_refusal <why> <needle> <helm args...>
  local why="$1" needle="$2" err; shift 2
  if err="$(helm template "$release" "$chart_dir" "$@" 2>&1)"; then
    fail "the chart must refuse to render: $why"
  fi
  grep -qF -- "$needle" <<<"$err" || fail "the refusal for '$why' does not name '$needle':
$err"
}
# args that satisfy everything except the one value a case removes.
mandatory_except() { # mandatory_except <database|kafka|deliveryPromise|<group key>>
  local skip="$1" out=()
  [[ "$skip" == database ]] || out+=(--set database.url=postgres://u@h/db)
  [[ "$skip" == kafka ]] || out+=(--set kafka.brokers=k:9092)
  [[ "$skip" == deliveryPromise ]] || out+=(--set deliveryPromise.url=http://dp)
  for g in "${groups[@]}"; do
    [[ "${g%%:*}" == "$skip" ]] || out+=(--set "config.${g%%:*}=${g#*:}")
  done
  printf '%s\n' "${out[@]}"
}
refusal_without() { # refusal_without <value to leave out> <needle>
  local args=()
  while IFS= read -r line; do args+=("$line"); done < <(mandatory_except "$1")
  expect_refusal "no $1" "$2" "${args[@]}"
}
refusal_without database "database.url or database.existingSecret"
refusal_without kafka "kafka.brokers"
refusal_without deliveryPromise "deliveryPromise.url"
for g in "${groups[@]}"; do refusal_without "${g%%:*}" "config.${g%%:*}"; done
expect_refusal "a *_MODE through extraEnv" "_MODE" "${base[@]}" --set 'extraEnv[0].name=CACHE_MODE' --set 'extraEnv[0].value=permissive'
expect_refusal "a *_MODE through extraEnv (off)" "_MODE" "${base[@]}" --set 'extraEnv[0].name=DEMAND_MODE' --set 'extraEnv[0].value=off'
expect_refusal "a consumer group through extraEnv" "OFFER_AVAILABILITY_CONSUMER_GROUP" "${base[@]}" --set 'extraEnv[0].name=OFFER_AVAILABILITY_CONSUMER_GROUP' --set 'extraEnv[0].value=x'
expect_refusal "a chart-owned variable through extraEnv" "DATABASE_URL" "${base[@]}" --set 'extraEnv[0].name=DATABASE_URL' --set 'extraEnv[0].value=x'
expect_refusal "a grace period under the shutdown bounds" "terminationGracePeriodSeconds" "${base[@]}" --set terminationGracePeriodSeconds=40
expect_refusal "a grace period equal to the shutdown bounds" "must exceed 75" "${base[@]}" --set terminationGracePeriodSeconds=75
expect_refusal "no grace period" "terminationGracePeriodSeconds" "${base[@]}" --set terminationGracePeriodSeconds=0
helm template "$release" "$chart_dir" "${base[@]}" --set terminationGracePeriodSeconds=76 >/dev/null \
  || fail "a 76s grace period (just above the 75s bounds) must still render"
# A longer drain delay raises the bar by the same amount.
expect_refusal "a 30s drain delay with the default grace period" "must exceed 100" "${base[@]}" --set config.shutdownDrainDelay=30s
helm template "$release" "$chart_dir" "${base[@]}" --set config.shutdownDrainDelay=30s --set terminationGracePeriodSeconds=101 >/dev/null \
  || fail "a 30s drain delay with a 101s grace period must render"
expect_refusal "a drain delay the chart cannot size" "config.shutdownDrainDelay" "${base[@]}" --set config.shutdownDrainDelay=soon
expect_refusal "an http address off the container port" "config.httpAddr" "${base[@]}" --set config.httpAddr=:9090
expect_refusal "an a2a address off the a2a container port" "a2a.httpAddr" "${base[@]}" --set a2a.enabled=true --set a2a.httpAddr=:9099
expect_refusal "an mcp address off the mcp container port" "mcp.httpAddr" "${base[@]}" --set mcp.enabled=true --set mcp.httpAddr=:9099
expect_refusal "a *_MODE through mcp.extraEnv" "_MODE" "${base[@]}" --set mcp.enabled=true --set 'mcp.extraEnv[0].name=CACHE_MODE' --set 'mcp.extraEnv[0].value=permissive'
expect_refusal "a consumer group through mcp.extraEnv" "OFFER_AVAILABILITY_CONSUMER_GROUP" "${base[@]}" --set mcp.enabled=true --set 'mcp.extraEnv[0].name=OFFER_AVAILABILITY_CONSUMER_GROUP' --set 'mcp.extraEnv[0].value=x'
expect_refusal "Kafka brokers through mcp.extraEnv" "KAFKA_BROKERS" "${base[@]}" --set mcp.enabled=true --set 'mcp.extraEnv[0].name=KAFKA_BROKERS' --set 'mcp.extraEnv[0].value=x:9092'
expect_refusal "the delivery-promise client through mcp.extraEnv" "DELIVERY_PROMISE_URL" "${base[@]}" --set mcp.enabled=true --set 'mcp.extraEnv[0].name=DELIVERY_PROMISE_URL' --set 'mcp.extraEnv[0].value=http://dp'
expect_refusal "a chart-owned variable through mcp.extraEnv" "DATABASE_URL" "${base[@]}" --set mcp.enabled=true --set 'mcp.extraEnv[0].name=DATABASE_URL' --set 'mcp.extraEnv[0].value=x'
expect_refusal "no database source behind the mcp server" "database.url or database.existingSecret" --set mcp.enabled=true --set kafka.brokers=k:9092 --set deliveryPromise.url=http://dp \
  --set config.offerAvailabilityConsumerGroup=a --set config.pricingConsumerGroup=b --set config.checkoutConsumerGroup=c
expect_refusal "no database source behind the a2a agent" "database.url or database.existingSecret" --set a2a.enabled=true --set kafka.brokers=k:9092 --set deliveryPromise.url=http://dp \
  --set config.offerAvailabilityConsumerGroup=a --set config.pricingConsumerGroup=b --set config.checkoutConsumerGroup=c

# The full render (ct lint's all-components values file) carries every optional
# template together, still exactly one Deployment and one Service.
together="$(helm template "$release" "$chart_dir" -f "$chart_dir/ci/all-components-values.yaml")"
grep -q 'app.kubernetes.io/component: api$' <<<"$together" || fail "the full render lacks the api component"
grep -q 'app.kubernetes.io/component: a2a$' <<<"$together" || fail "the full render lacks the a2a component"
grep -q 'app.kubernetes.io/component: mcp$' <<<"$together" || fail "the full render lacks the mcp component"
[[ "$(grep -c '^kind: Deployment' <<<"$together")" == 3 ]] || fail "the full render must carry exactly the api, a2a and mcp Deployments"
[[ "$(grep -c '^kind: Service$' <<<"$together")" == 3 ]] || fail "the full render must carry exactly the api, a2a and mcp Services"
[[ "$(grep -c '^kind: HTTPRoute' <<<"$together")" == 3 ]] || fail "the full render must carry the api, a2a and mcp HTTPRoutes"

# --- observability standard v2 (ADR 0012) --------------------------------------
# Every component gets the OTLP endpoint, its own service name, the version and
# the environment.
obs_args=(--set a2a.enabled=true --set mcp.enabled=true --set environment=obs-test --set image.tag=9.9.9)
for component in deployment:shopping-cart mcp-deployment:shopping-cart-mcp a2a-deployment:shopping-cart-a2a; do
  template="${component%%:*}.yaml"
  rendered="$(helm template "$release" "$chart_dir" "${base[@]}" "${obs_args[@]}" --show-only "templates/$template")"
  [[ "$(env_value "$rendered" OTEL_EXPORTER_OTLP_ENDPOINT || true)" == "otel-collector.observability.svc.cluster.local:4317" ]] || fail "$template: OTEL_EXPORTER_OTLP_ENDPOINT missing"
  [[ "$(env_value "$rendered" OTEL_SERVICE_NAME || true)" == "${component##*:}" ]] || fail "$template: OTEL_SERVICE_NAME is not ${component##*:}"
  [[ "$(env_value "$rendered" SERVICE_VERSION || true)" == "9.9.9" ]] || fail "$template: SERVICE_VERSION missing"
  [[ "$(env_value "$rendered" ENVIRONMENT || true)" == "obs-test" ]] || fail "$template: ENVIRONMENT (deployment.environment.name) missing"
done
# The colocated agents pod keeps both containers' telemetry env.
agents="$(helm template "$release" "$chart_dir" "${base[@]}" "${obs_args[@]}" --set agents.colocate=true --show-only templates/agents-deployment.yaml)"
for var in OTEL_EXPORTER_OTLP_ENDPOINT OTEL_SERVICE_NAME SERVICE_VERSION ENVIRONMENT; do
  [[ "$(grep -c "name: $var\$" <<<"$agents")" == "2" ]] || fail "agents-deployment.yaml: $var must be set on both containers"
done

echo "PASS: shopping-cart chart render assertions"
