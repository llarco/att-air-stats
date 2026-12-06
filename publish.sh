#!/usr/bin/env bash
set -euo pipefail

# Publishes versioned linux/amd64 OCI images and the OCI Helm chart to GHCR.
# Usage: ./publish.sh 0.3.0
VERSION="${1:?Usage: $0 <semver-without-v, e.g. 0.3.0>}"
IMAGE_TAG="v${VERSION#v}"
CHART_VERSION="${VERSION#v}"
CHART_REGISTRY="oci://ghcr.io/llarco/charts"

echo "=== 1. Running Bazel tests ==="
bazel test --test_output=errors //pkg/... //services/web-monitor:web_monitor_test //services/web-monitor/web:typecheck_test

echo "=== 2. Pushing OCI images to GHCR (tag: $IMAGE_TAG + latest) ==="
bazel run //cmd/collector:push -- --tag "$IMAGE_TAG" --tag latest
bazel run //services/web-monitor:push -- --tag "$IMAGE_TAG" --tag latest

echo "=== 3. Packaging and pushing OCI Helm chart ($CHART_REGISTRY/att-air-stats:$CHART_VERSION) ==="
TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT
helm lint charts/att-air-stats
helm package charts/att-air-stats \
  --version "$CHART_VERSION" \
  --app-version "$CHART_VERSION" \
  --destination "$TMP_DIR"
helm push "$TMP_DIR/att-air-stats-${CHART_VERSION}.tgz" "$CHART_REGISTRY"

echo "=== Published cleanly! ==="
echo "  Images: ghcr.io/llarco/att-air-stats/{collector,web-monitor}:${IMAGE_TAG}"
echo "  Chart:  ${CHART_REGISTRY}/att-air-stats:${CHART_VERSION}"
