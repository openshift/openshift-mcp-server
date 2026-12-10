#!/bin/bash
set -euo pipefail

export KUBECONFIG="${SHARED_DIR}/kubeconfig"

# The ipi-aws workflow provides oc; the e2e suite expects kubectl
if ! command -v kubectl >/dev/null 2>&1; then
    mkdir -p /tmp/bin
    ln -s "$(command -v oc)" /tmp/bin/kubectl
    export PATH="/tmp/bin:${PATH}"
fi

# The test pod runs in the build-farm cluster which sets in-cluster env vars.
# The MCP server would auto-detect these and talk to the build farm instead of
# the IPI cluster. Unset them so it falls back to KUBECONFIG.
unset KUBERNETES_SERVICE_HOST KUBERNETES_SERVICE_PORT

export MCP_SERVER_IMAGE="${IMAGE_OPENSHIFT_MCP_SERVER}"

make e2e-ci-setup
make e2e-ci-test

# Observability e2e: install Tempo/Loki (+ platform monitoring already present),
# run the full suite, always tear stacks down (ephemeral CI cluster).
cleanup_observability_e2e() {
    echo "==> Cleaning up observability e2e stacks"
    make clean-observability-e2e || true
}
trap cleanup_observability_e2e EXIT

# Install stacks individually so a missing operator (e.g. loki-operator not in
# the OCP catalog) or a partial rollout does not block the entire job.
# Propagate setup failures via SKIP_OBS_* so requireTempoStacks()/requireLokiStack()
# skip explicitly (existence alone is not enough for a half-installed stack).
if ! ./hack/e2e/observability/setup-openshift.sh tempo; then
    echo "WARNING: Tempo setup failed; Tempo tests will be skipped"
    export SKIP_OBS_TEMPO=1
fi
if ! ./hack/e2e/observability/setup-openshift.sh loki; then
    echo "WARNING: Loki setup failed; Loki tests will be skipped"
    export SKIP_OBS_LOKI=1
fi

# OpenShift-specific in-process suite: route discovery + tool calls via an
# in-process server (pkg/observability/tests).
make test-observability-e2e

# Shared upstream TestObs* suites (test/e2e/obs_*) against the Helm-deployed
# server; same four toolsets as above via the deployed-server path.
# Endpoints and auth differ from the minikube setup: platform monitoring sits behind an
# OAuth proxy (https + prometheus-k8s SA token) and the OCP LokiStack lives in
# observability-loki; the Tempo stacks (tracing/tempo1) match the minikube defaults.
export OBS_PROMETHEUS_URL="https://prometheus-k8s.openshift-monitoring.svc:9091"
export OBS_ALERTMANAGER_URL="https://alertmanager-main.openshift-monitoring.svc:9093"
export OBS_LOKI_NAMESPACE="observability-loki"
export OBS_LOKI_NAME="observability-loki"
# Platform monitoring's OAuth proxy rejects the CI kubeconfig's client certs;
# mint a short-lived prometheus-k8s SA token (forwarded as MCP Authorization).
export PROMETHEUS_K8S_TOKEN="$(oc create token prometheus-k8s -n openshift-monitoring --duration=45m 2>/dev/null \
    || kubectl create token prometheus-k8s -n openshift-monitoring --duration=45m)"
make e2e-ci-test-obs
